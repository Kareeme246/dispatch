package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

type trustDaemon struct {
	d        *Daemon
	st       *store.Store
	state    string
	worktree string
	mu       sync.Mutex
	launches []string
	fail     map[string]error
}

func (td *trustDaemon) failing(command string) error {
	td.mu.Lock()
	defer td.mu.Unlock()
	return td.fail[command]
}

func (td *trustDaemon) setFailure(command string, err error) {
	td.mu.Lock()
	defer td.mu.Unlock()
	td.fail = map[string]error{command: err}
}

func (td *trustDaemon) lastLaunch() string {
	td.mu.Lock()
	defer td.mu.Unlock()
	if len(td.launches) == 0 {
		return ""
	}
	return td.launches[len(td.launches)-1]
}

func newTrustDaemon(t *testing.T, leaseIsWorktree bool) *trustDaemon {
	t.Helper()
	root, err := filepath.EvalSymlinks(shortTempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	repo := filepath.Join(root, "repo")
	td := &trustDaemon{state: filepath.Join(home, ".claude-work", ".claude.json"), worktree: filepath.Join(root, "pool", "app")}
	for _, dir := range []string{filepath.Dir(td.state), repo} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(td.state, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	steps := [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
		{"worktree", "add", "-q", "--detach", td.worktree},
	}
	if !leaseIsWorktree {
		steps[2] = []string{"init", "-q", td.worktree}
	}
	for _, args := range steps {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	shell := execx.NewOSRunner()
	_, st, _, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case td.failing(name) != nil && (name == "sh" && strings.Contains(joined, "dispatch-trust") || strings.HasPrefix(joined, "window new")):
			return nil, nil, td.failing(name)
		case name == "sh":
			return shell.Run(context.Background(), dir, name, args...)
		case name == "resource-monitor-axi":
			return []byte(`{"local":{"host":"workstation.local","alias":"local","verdict":"free","cpuPct":10,"memPct":20}}`), nil, nil
		case name == "treehouse" && strings.HasPrefix(joined, "get"):
			return fmt.Appendf(nil, `{"path":%q,"branch":"dispatch/7-abcd"}`, td.worktree), nil, nil
		case name == "rex" && strings.HasPrefix(joined, "hosts"):
			return []byte(`{"hosts":[]}`), nil, nil
		case name == "rex" && strings.HasPrefix(joined, "ls"):
			return []byte(`{"sessions":[{"session_id":"sess","label":"dispatch-dispatch"}]}`), nil, nil
		case name == "rex" && strings.HasPrefix(joined, "window new"):
			td.mu.Lock()
			defer td.mu.Unlock()
			td.launches = append(td.launches, joined)
			return fmt.Appendf(nil, `{"window_id":"win-%d","block_id":"blk-%d"}`, len(td.launches), len(td.launches)), nil, nil
		case name == "rex" && strings.HasPrefix(joined, "block inspect"):
			return nil, []byte("Error: block not found"), fmt.Errorf("exit 1")
		}
		return nil, nil, nil
	})
	td.d, td.st = d, st
	d.cfg.Harnesses["claude-work"] = config.HarnessConfig{Adapter: "claude", Env: map[string]string{"CLAUDE_CONFIG_DIR": "~/.claude-work"}}
	project, err := st.GetProject("dispatch")
	if err != nil {
		t.Fatal(err)
	}
	project.LocalPath = repo
	if _, err := st.UpsertProject(project); err != nil {
		t.Fatal(err)
	}
	return td
}

func (td *trustDaemon) start(t *testing.T, harnessName string) model.Run {
	t.Helper()
	run, err := td.d.DispatchRun(context.Background(), model.DispatchRequest{Project: "dispatch", Source: "github", IssueID: "7", Harness: harnessName})
	if err != nil {
		t.Fatal(err)
	}
	if err := td.d.TickScheduler(context.Background()); err != nil {
		t.Fatal(err)
	}
	run, err = td.st.GetRun(run.ID)
	if err != nil || run.Status != model.RunWorking {
		t.Fatalf("expected a working run, got %+v %v", run, err)
	}
	return run
}

func (td *trustDaemon) resume(t *testing.T, run model.Run) model.Run {
	t.Helper()
	run.Status = model.RunParked
	run.RexBlockID = ""
	run, err := td.st.UpdateRun(run)
	if err != nil {
		t.Fatal(err)
	}
	run, err = td.d.ResumeRun(context.Background(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func (td *trustDaemon) events(t *testing.T, run model.Run, eventType string) []string {
	t.Helper()
	all, err := td.st.ReadEvents(run.RunDir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ev := range all {
		if ev.Type == eventType {
			out = append(out, ev.Message)
		}
	}
	return out
}

func TestRunTrustsLeasedWorktreeOnStartAndResume(t *testing.T) {
	td := newTrustDaemon(t, true)
	run := td.start(t, "claude-work")
	recorded := func() bool {
		data, err := os.ReadFile(td.state)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(data), fmt.Sprintf(`%q: {"hasTrustDialogAccepted": true}`, td.worktree))
	}
	if !recorded() || len(td.events(t, run, "trusted")) != 1 {
		t.Fatalf("expected the lease to be trusted on start, events %v", td.events(t, run, "trusted"))
	}
	if err := os.WriteFile(td.state, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	run = td.resume(t, run)
	if !recorded() || len(td.events(t, run, "trusted")) != 2 || len(td.events(t, run, "trust_skipped")) != 0 {
		t.Fatalf("expected the lease to be trusted on resume, events %v", td.events(t, run, "trusted"))
	}
}

func TestRunPassesTrustOverrideToTheAgent(t *testing.T) {
	td := newTrustDaemon(t, true)
	want := "projects={\"" + td.worktree + "\"={trust_level=\"trusted\"}}"
	run := td.start(t, "codex")
	if !strings.Contains(td.lastLaunch(), want) {
		t.Fatalf("start command misses %s: %s", want, td.lastLaunch())
	}
	for _, sessionID := range []string{"", "11111111-2222-4333-8444-555555555555"} {
		run.HarnessSessionID = sessionID
		td.resume(t, run)
		launch := td.lastLaunch()
		if !strings.Contains(launch, "'codex' resume") || !strings.Contains(launch, sessionID) || !strings.Contains(launch, "FALLBACK_PROMPT") {
			t.Fatalf("expected a resume of %q with a fallback: %s", sessionID, launch)
		}
		if strings.Count(launch, want) != 2 {
			t.Fatalf("expected the resume and its fallback to carry %s: %s", want, launch)
		}
		var err error
		if run, err = td.st.GetRun(run.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRunTrustsLeasedWorktreeWhenProvisioningIsRetried(t *testing.T) {
	td := newTrustDaemon(t, true)
	td.setFailure("rex", errors.New("dial tcp: i/o timeout"))
	run, err := td.d.DispatchRun(context.Background(), model.DispatchRequest{Project: "dispatch", Source: "github", IssueID: "7", Harness: "claude-work"})
	if err != nil {
		t.Fatal(err)
	}
	if err := td.d.TickScheduler(context.Background()); err != nil {
		t.Fatal(err)
	}
	run, err = td.st.GetRun(run.ID)
	if err != nil || run.Status != model.RunQueued || run.ProvisionAttempts != 1 {
		t.Fatalf("expected a queued retry, got %+v %v", run, err)
	}
	if err := os.WriteFile(td.state, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	td.setFailure("", nil)
	run.NextRetryAt = nil
	if _, err := td.st.UpdateRun(run); err != nil {
		t.Fatal(err)
	}
	if err := td.d.TickScheduler(context.Background()); err != nil {
		t.Fatal(err)
	}
	run, err = td.st.GetRun(run.ID)
	if err != nil || run.Status != model.RunWorking {
		t.Fatalf("expected the retry to start, got %+v %v", run, err)
	}
	data, err := os.ReadFile(td.state)
	if err != nil || !strings.Contains(string(data), td.worktree) || len(td.events(t, run, "trusted")) != 2 {
		t.Fatalf("expected the retry to trust the lease again, got %s %v", data, err)
	}
}

func TestRunLaunchesWhenTheTrustCheckCannotRun(t *testing.T) {
	td := newTrustDaemon(t, true)
	td.setFailure("sh", errors.New("host is unreachable"))
	run := td.start(t, "claude-work")
	if skipped := td.events(t, run, "trust_skipped"); len(skipped) != 1 || !strings.Contains(skipped[0], "unreachable") {
		t.Fatalf("expected the failure in the run events, got %v", skipped)
	}
}

func TestRunLaunchesUntrustedWhenTheLeaseLooksWrong(t *testing.T) {
	td := newTrustDaemon(t, false)
	run := td.start(t, "claude-work")
	skipped := td.events(t, run, "trust_skipped")
	if len(skipped) != 1 || !strings.Contains(skipped[0], "not a worktree of the registered project's repository") {
		t.Fatalf("expected the reason in the run events, got %v", skipped)
	}
	if data, err := os.ReadFile(td.state); err != nil || string(data) != "{}" {
		t.Fatalf("expected claude's state to be untouched, got %s %v", data, err)
	}
	if td.lastLaunch() == "" {
		t.Fatal("expected the agent to launch anyway")
	}
}
