package daemon

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func sendTo(d *Daemon, run model.Run, text string) (ipc.RunActionResult, error) {
	return d.RunAction(context.Background(), ipc.RunActionParams{ID: run.ID, Kind: model.ActionSend, Text: text})
}

func TestSendTypesTheMessage(t *testing.T) {
	cases := map[string]struct {
		agent *fakeAgent
		want  string
	}{
		"idle agent starts":     {&fakeAgent{status: idleStatus, answered: true}, "started working"},
		"idle agent stays idle": {&fakeAgent{status: idleStatus}, "has not started working"},
		"busy agent":            {&fakeAgent{status: workingStatus}, "is busy"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			d, _, run := newActionRun(t, tc.agent, nil)
			res, err := sendTo(d, run, "- fix it\r\n- then /test")
			if err != nil || !strings.Contains(res.Message, tc.want) {
				t.Fatalf("got %q, %v, want %q", res.Message, err, tc.want)
			}
			want := []string{"send", "--submit", "-b", "block:b1", "--", "- fix it\n- then /test"}
			if sent := tc.agent.sends(); len(sent) != 1 || !slices.Equal(sent[0], want) {
				t.Fatalf("sent %q, want %q", sent, want)
			}
			events, err := os.ReadFile(filepath.Join(run.RunDir, ipc.EventsLog))
			if err != nil || !strings.Contains(string(events), "action.send") {
				t.Fatalf("the send is not in the events: %s %v", events, err)
			}
		})
	}
}

func TestSendNeverAnswersAPrompt(t *testing.T) {
	blockedOn := func(kind string) string { return strings.Replace(permissionStatus, "permission", kind, 1) }
	cases := map[string]struct {
		status, harness, want string
		exited                bool
	}{
		"permission":           {status: permissionStatus, harness: "claude", want: "approve, deny or jump"},
		"question":             {status: blockedOn("question"), harness: "claude", want: "jump to it"},
		"login":                {status: blockedOn("auth"), harness: "claude", want: "jump to it"},
		"unknown block":        {status: blockedOn(""), harness: "claude", want: "jump to it"},
		"error":                {status: strings.Replace(idleStatus, "done", "error", 1), harness: "claude", want: "jump to it"},
		"no status":            {status: `{"records":[]}`, harness: "claude", want: "reports no status"},
		"busy, prompts unseen": {status: workingStatus, harness: "pi", want: "a prompt may be open"},
		"unreadable status":    {status: "not json", harness: "claude", want: "could not check the agent"},
		"finished":             {status: strings.Replace(idleStatus, "done", "finished", 1), harness: "claude", want: "it is finished"},
		"exited":               {status: idleStatus, harness: "claude", want: "it has exited", exited: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			agent := &fakeAgent{status: tc.status, answered: true, exited: tc.exited}
			d, _, run := newActionRun(t, agent, func(r *model.Run) { r.Harness = tc.harness })
			_, err := sendTo(d, run, "yes")
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "Nothing was sent") {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			if sent := agent.sends(); len(sent) != 0 {
				t.Fatalf("typed %q into a prompt", sent)
			}
		})
	}
}

func TestSendChecksTheTextItself(t *testing.T) {
	agent := &fakeAgent{status: idleStatus}
	d, _, run := newActionRun(t, agent, nil)
	for text, want := range map[string]string{"": "empty", "x\x1b[201~\r": "control character", strings.Repeat("x", model.MaxMessageBytes+1): "limit"} {
		if _, err := sendTo(d, run, text); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "Nothing was sent") {
			t.Fatalf("got %v, want %q", err, want)
		}
	}
	if sent := agent.sends(); len(sent) != 0 {
		t.Fatalf("sent %q", sent)
	}
}

func TestPollsRecordWhyAMessageIsRefused(t *testing.T) {
	agent := &fakeAgent{status: permissionStatus, screen: promptScreen(t, "claude-bash")}
	d, st, run := newActionRun(t, agent, nil)
	if got := pollRun(t, d, st, run.ID); got.SendRefusal != "approve, deny or jump to it first" {
		t.Fatalf("refusal %q", got.SendRefusal)
	}
	agent.mu.Lock()
	agent.status = idleStatus
	agent.mu.Unlock()
	if got := pollRun(t, d, st, run.ID); got.SendRefusal != "" {
		t.Fatalf("refusal %q", got.SendRefusal)
	}
}

func TestSendToAnOlderServerSaysSo(t *testing.T) {
	f := newRealm(t, 1)
	mirror, _ := f.startOnServer("server1")
	f.wires["server1"].rule("run.act", wireRule{refusal: &ipc.Response{Error: ipc.UnknownRunAction(model.ActionSend).Error()}})
	_, err := f.client.RunAction(context.Background(), ipc.RunActionParams{ID: mirror.ID, Kind: model.ActionSend, Text: "hello"})
	if err == nil || !strings.Contains(err.Error(), "dispatch server update server1") || !strings.Contains(err.Error(), "Nothing was sent") {
		t.Fatalf("got %v", err)
	}
}

func TestNothingIsSentWhenTheProcessCannotBeRead(t *testing.T) {
	cases := map[model.RunActionKind]string{
		model.ActionSend:          idleStatus,
		model.ActionApproveDesign: idleStatus,
		model.ActionApprove:       permissionStatus,
		model.ActionDeny:          permissionStatus,
	}
	for kind, status := range cases {
		t.Run(string(kind), func(t *testing.T) {
			agent := &fakeAgent{
				status: status, screen: promptScreen(t, "claude-bash"), answered: true,
				worktree: "head=abc1234\ndirty=0\nunpushed=0\ndelivered=0\n",
			}
			d, st, run := newActionRun(t, agent, func(r *model.Run) {
				r.Task, r.DesignHook, r.WorktreePath = model.TaskDesignImplement, "native-plan", "/tmp/wt"
			})
			if err := os.WriteFile(filepath.Join(run.ArtifactDir, designSummaryFile), []byte("# plan\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			before := pollRun(t, d, st, run.ID)
			act, _ := before.Action(kind)
			agent.mu.Lock()
			agent.procErr = context.DeadlineExceeded
			agent.mu.Unlock()
			_, err := d.RunAction(context.Background(), ipc.RunActionParams{ID: run.ID, Kind: kind, PromptHash: act.PromptHash, Text: "hello"})
			if err == nil || !strings.Contains(err.Error(), "could not check the agent. Nothing was sent") {
				t.Fatalf("got %v", err)
			}
			if sent := agent.sends(); len(sent) != 0 {
				t.Fatalf("sent %q", sent)
			}
			if after := pollRun(t, d, st, run.ID); after.Status != before.Status || after.SendRefusal != before.SendRefusal {
				t.Fatalf("poll changed the run from %s %q to %s %q", before.Status, before.SendRefusal, after.Status, after.SendRefusal)
			}
		})
	}
}
