package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

type fakeAgent struct {
	mu       sync.Mutex
	status   string
	screen   string
	readErr  error
	answered bool
	sent     [][]string
	hosts    map[string]bool
	worktree string
}

const (
	permissionStatus = `{"records":[{"state":"blocked","kind":"permission","app":"claude-code","msg":"approve Bash","updated_at":"2026-12-25T19:42:30Z"}]}`
	workingStatus    = `{"records":[{"state":"working","app":"claude-code","updated_at":"2026-12-25T19:42:40Z"}]}`
	idleStatus       = `{"records":[{"state":"done","app":"claude-code","updated_at":"2026-12-25T19:43:00Z"}]}`
)

func (a *fakeAgent) handle(_, name string, args []string) ([]byte, []byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if name == "ssh" || name == "sh" {
		if strings.Contains(strings.Join(args, " "), "design-summary.md") {
			return []byte("yes\n"), nil, nil
		}
		return []byte(a.worktree), nil, nil
	}
	if name != "rex" {
		return nil, nil, nil
	}
	if len(args) > 1 && args[0] == "-S" {
		a.hosts[args[1]] = true
		args = args[2:]
	}
	switch {
	case args[0] == "send-key" || args[0] == "send":
		a.sent = append(a.sent, args)
		if a.answered {
			a.status = workingStatus
		}
	case slices.Contains(args, "program_status"):
		return []byte(a.status), nil, nil
	case slices.Contains(args, "process"):
		return []byte(`{"running":true}`), nil, nil
	case slices.Contains(args, "format"):
		if a.readErr != nil {
			return nil, []byte("boom"), a.readErr
		}
		data, _ := json.Marshal(map[string]string{"content": a.screen})
		return data, nil, nil
	}
	return nil, nil, nil
}

func (a *fakeAgent) sends() [][]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.sent)
}

func promptScreen(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "approval", "testdata", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func newActionRun(t *testing.T, agent *fakeAgent, change func(*model.Run)) (*Daemon, *store.Store, model.Run) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	agent.hosts = map[string]bool{}
	cfg, st, _, d := setupTestEnv(t, agent.handle)
	cfg.Hosts = []config.HostConfig{{Alias: "worker1", Transport: "rex", SSH: "dev@worker1.local", RexHost: "worker1", ResourceHost: "worker1.local"}}
	run := model.Run{
		ID: "run-act", Project: "dispatch", Source: "github", IssueID: "7", Harness: "claude", Task: model.TaskImplement,
		AssignedHost: "local", Status: model.RunWorking, RexSessionID: "session:s1", RexWindowID: "window:w1", RexBlockID: "block:b1",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if change != nil {
		change(&run)
	}
	run, err := st.CreateRun(run)
	if err != nil {
		t.Fatal(err)
	}
	return d, st, run
}

func pollRun(t *testing.T, d *Daemon, st *store.Store, id string) model.Run {
	t.Helper()
	if err := d.PollStatuses(context.Background()); err != nil {
		t.Fatal(err)
	}
	run, err := st.GetRun(id)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestApproveSendsKeysOnlyForThePromptTheUserSaw(t *testing.T) {
	for _, host := range []string{"local", "worker1"} {
		for kind, key := range map[model.RunActionKind]string{model.ActionApprove: "1", model.ActionDeny: "escape"} {
			t.Run(host+" "+string(kind), func(t *testing.T) {
				agent := &fakeAgent{status: permissionStatus, screen: promptScreen(t, "claude-bash"), answered: true}
				d, st, run := newActionRun(t, agent, func(r *model.Run) {
					r.AssignedHost = host
					if host != "local" {
						r.RexHost = host
					}
				})
				run = pollRun(t, d, st, run.ID)
				act, ok := run.Action(kind)
				if !ok || !act.Pending || act.PromptHash == "" {
					t.Fatalf("no pending %s action: %+v", kind, run.Actions)
				}
				if approve, _ := run.Action(model.ActionApprove); !strings.Contains(approve.Prompt, "touch lab-output.txt && echo created") {
					t.Fatalf("prompt not stored: %+v", approve)
				}
				if _, err := d.RunAction(context.Background(), ipc.RunActionParams{ID: run.ID, Kind: kind, PromptHash: act.PromptHash}); err != nil {
					t.Fatal(err)
				}
				want := []string{"send-key", "-b", "block:b1", key}
				if sent := agent.sends(); len(sent) != 1 || !slices.Equal(sent[0], want) {
					t.Fatalf("sent %v, want %v", sent, want)
				}
				if agent.hosts["worker1"] != (host == "worker1") {
					t.Fatalf("wrong rex host used: %v", agent.hosts)
				}
				if got := pollRun(t, d, st, run.ID); len(got.Actions) != 0 || got.BlockedOn != "" {
					t.Fatalf("answered prompt still offered: %+v", got.Actions)
				}
			})
		}
	}
}

func TestApproveSendsNothingWhenThePromptIsNotTheOneSeen(t *testing.T) {
	cases := map[string]struct {
		change func(*fakeAgent)
		want   string
	}{
		"other command": {func(a *fakeAgent) {
			a.screen = strings.ReplaceAll(a.screen, "touch lab-output.txt", "rm -rf /")
		}, "changed since you saw it"},
		"same text asked again": {func(a *fakeAgent) {
			a.status = strings.Replace(permissionStatus, "19:42:30", "19:50:00", 1)
		}, "changed since you saw it"},
		"answered in the session": {func(a *fakeAgent) { a.status = workingStatus }, "no longer waiting"},
		"question instead": {func(a *fakeAgent) {
			a.status = strings.Replace(permissionStatus, "permission", "question", 1)
		}, "no longer waiting"},
		"another program": {func(a *fakeAgent) {
			a.status = strings.Replace(permissionStatus, "claude-code", "vim", 1)
		}, "nothing was sent"},
		"unreadable terminal": {func(a *fakeAgent) { a.readErr = errors.New("exit 1") }, "nothing was sent"},
		"prompt gone":         {func(a *fakeAgent) { a.screen = "$ " }, "nothing was sent"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			agent := &fakeAgent{status: permissionStatus, screen: promptScreen(t, "claude-bash"), answered: true}
			d, st, run := newActionRun(t, agent, nil)
			run = pollRun(t, d, st, run.ID)
			act, _ := run.Action(model.ActionApprove)
			agent.mu.Lock()
			tc.change(agent)
			agent.mu.Unlock()
			_, err := d.RunAction(context.Background(), ipc.RunActionParams{ID: run.ID, Kind: model.ActionApprove, PromptHash: act.PromptHash})
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			if sent := agent.sends(); len(sent) != 0 {
				t.Fatalf("typed %v into a session that moved on", sent)
			}
		})
	}
}

func TestApproveNeedsAHash(t *testing.T) {
	agent := &fakeAgent{status: permissionStatus, screen: promptScreen(t, "claude-bash")}
	d, _, run := newActionRun(t, agent, nil)
	if _, err := d.RunAction(context.Background(), ipc.RunActionParams{ID: run.ID, Kind: model.ActionApprove}); err == nil {
		t.Fatal("approved without a prompt hash")
	}
	if sent := agent.sends(); len(sent) != 0 {
		t.Fatalf("sent %v", sent)
	}
}

func TestApproveReportsAPromptThatStaysOpen(t *testing.T) {
	agent := &fakeAgent{status: permissionStatus, screen: promptScreen(t, "claude-bash")}
	d, st, run := newActionRun(t, agent, nil)
	run = pollRun(t, d, st, run.ID)
	act, _ := run.Action(model.ActionApprove)
	if _, err := d.RunAction(context.Background(), ipc.RunActionParams{ID: run.ID, Kind: model.ActionApprove, PromptHash: act.PromptHash}); err == nil || !strings.Contains(err.Error(), "still open") {
		t.Fatalf("got %v", err)
	}
}

func TestOnlyJumpIsOfferedWhenDispatchCannotAnswer(t *testing.T) {
	cases := map[string]struct {
		harness, screen, status, note string
	}{
		"unverified harness": {"agy", "claude-bash", permissionStatus, "cannot answer permission prompts from agy"},
		"clipped prompt":     {"claude", "claude-tall", permissionStatus, "does not fit"},
		"question":           {"claude", "claude-bash", strings.Replace(permissionStatus, "permission", "question", 1), ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			agent := &fakeAgent{status: tc.status, screen: promptScreen(t, tc.screen)}
			d, st, run := newActionRun(t, agent, func(r *model.Run) { r.Harness = tc.harness })
			run = pollRun(t, d, st, run.ID)
			if len(run.Actions) != 1 || run.Actions[0].Kind != model.ActionJump || !strings.Contains(run.Actions[0].Note, tc.note) {
				t.Fatalf("actions %+v", run.Actions)
			}
		})
	}
}

func TestWaitingTimeSurvivesPolls(t *testing.T) {
	agent := &fakeAgent{status: permissionStatus, screen: promptScreen(t, "claude-bash")}
	d, st, run := newActionRun(t, agent, nil)
	first := pollRun(t, d, st, run.ID)
	time.Sleep(5 * time.Millisecond)
	second := pollRun(t, d, st, run.ID)
	if !first.WaitingSince().Equal(second.WaitingSince()) || !first.UpdatedAt.Equal(second.UpdatedAt) {
		t.Fatalf("an unchanged prompt was saved again: %v then %v", first.WaitingSince(), second.WaitingSince())
	}
}

func TestApproveDesign(t *testing.T) {
	clean := "head=abc1234\ndirty=0\nunpushed=0\ndelivered=0\n"
	for _, host := range []string{"local", "worker1"} {
		t.Run(host, func(t *testing.T) {
			agent := &fakeAgent{status: idleStatus, worktree: clean}
			d, st, run := newActionRun(t, agent, func(r *model.Run) {
				r.Task, r.DesignHook, r.WorktreePath, r.AssignedHost = model.TaskDesignImplement, "native-plan", "/tmp/wt", host
				if host != "local" {
					r.RexHost = host
				}
			})
			if host == "local" {
				if err := os.WriteFile(filepath.Join(run.ArtifactDir, designSummaryFile), []byte("# plan\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			run = pollRun(t, d, st, run.ID)
			if act, ok := run.Action(model.ActionApproveDesign); !ok || !act.Pending {
				t.Fatalf("no approve-design action: %+v", run.Actions)
			}
			if _, err := d.RunAction(context.Background(), ipc.RunActionParams{ID: run.ID, Kind: model.ActionApproveDesign}); err != nil {
				t.Fatal(err)
			}
			want := []string{"send", "--submit", "-b", "block:b1", designApprovedMessage}
			if sent := agent.sends(); len(sent) != 1 || !slices.Equal(sent[0], want) {
				t.Fatalf("sent %v", sent)
			}
		})
	}
}

func TestApproveDesignNeverAnswersAPermissionPrompt(t *testing.T) {
	agent := &fakeAgent{status: permissionStatus, screen: promptScreen(t, "claude-bash"), worktree: "head=abc1234\ndirty=0\nunpushed=0\n"}
	d, _, run := newActionRun(t, agent, func(r *model.Run) {
		r.Task, r.DesignHook, r.WorktreePath = model.TaskDesignImplement, "native-plan", "/tmp/wt"
	})
	if err := os.WriteFile(filepath.Join(run.ArtifactDir, designSummaryFile), []byte("# plan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RunAction(context.Background(), ipc.RunActionParams{ID: run.ID, Kind: model.ActionApproveDesign}); err == nil {
		t.Fatal("sent a message with Enter to a blocked agent")
	}
	if sent := agent.sends(); len(sent) != 0 {
		t.Fatalf("sent %v", sent)
	}
}

func TestStartedImplementationHidesApproveDesign(t *testing.T) {
	for name, wt := range map[string]string{
		"commit": "head=abc1234\ndirty=0\nunpushed=1\n",
		"dirty":  "head=abc1234\ndirty=2\nunpushed=0\n",
	} {
		t.Run(name, func(t *testing.T) {
			agent := &fakeAgent{status: idleStatus, worktree: wt}
			d, st, run := newActionRun(t, agent, func(r *model.Run) {
				r.Task, r.DesignHook, r.WorktreePath = model.TaskDesignImplement, "native-plan", "/tmp/wt"
			})
			if err := os.WriteFile(filepath.Join(run.ArtifactDir, designSummaryFile), []byte("# plan\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			run = pollRun(t, d, st, run.ID)
			if _, ok := run.Action(model.ActionApproveDesign); ok {
				t.Fatalf("offered after implementation began: %+v", run.Actions)
			}
		})
	}
}

func TestOpenBoardReturnsALocalBoardURL(t *testing.T) {
	board := "http://127.0.0.1:4387/session/abc"
	agent := &fakeAgent{status: workingStatus}
	d, st, run := newActionRun(t, agent, func(r *model.Run) { r.Task, r.DesignHook = model.TaskDesign, "lavish-axi" })
	if err := os.WriteFile(filepath.Join(run.ArtifactDir, "board-url.txt"), []byte(board+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run = pollRun(t, d, st, run.ID)
	if act, ok := run.Action(model.ActionOpenBoard); !ok || !act.Pending || act.URL != board || !run.NeedsUser() {
		t.Fatalf("no open-board action: %+v", run.Actions)
	}
	res, err := d.RunAction(context.Background(), ipc.RunActionParams{ID: run.ID, Kind: model.ActionOpenBoard})
	if err != nil || res.URL != board {
		t.Fatalf("got %q, %v", res.URL, err)
	}
	if err := os.WriteFile(filepath.Join(run.ArtifactDir, designSummaryFile), []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run = pollRun(t, d, st, run.ID)
	if act, ok := run.Action(model.ActionOpenBoard); !ok || act.Pending {
		t.Fatalf("a finished design still waits on the board: %+v", run.Actions)
	}
}

func TestRunActOverIPC(t *testing.T) {
	agent := &fakeAgent{status: permissionStatus, screen: promptScreen(t, "claude-bash"), answered: true}
	d, st, run := newActionRun(t, agent, nil)
	run = pollRun(t, d, st, run.ID)
	act, _ := run.Action(model.ActionApprove)
	params, _ := json.Marshal(ipc.RunActionParams{ID: run.ID, Kind: model.ActionApprove, PromptHash: act.PromptHash})
	resp, _ := d.dispatchRPC(context.Background(), ipc.Request{Method: "run.act", Params: params})
	if !resp.OK {
		t.Fatal(resp.Error)
	}
	params, _ = json.Marshal(ipc.RunActionParams{ID: run.ID, Kind: "launch-missiles"})
	if resp, _ := d.dispatchRPC(context.Background(), ipc.Request{Method: "run.act", Params: params}); resp.OK {
		t.Fatal("accepted an unknown action")
	}
}
