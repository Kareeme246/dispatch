package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

type fakeReleases struct {
	calls  []ipc.ReleaseRunParams
	reason string
}

func (d *fakeDaemon) ReleaseRun(_ context.Context, params ipc.ReleaseRunParams) (ipc.CloseRunResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := &d.sessionState().releases
	st.calls = append(st.calls, params)
	run := model.Run{
		ID: params.ID, Project: "alpha", Source: "github", IssueID: "42", Task: model.TaskImplement, Status: model.RunIdle,
		MergePolicy: model.MergeHuman, ReviewMethod: model.ReviewSelf, PRNumber: 58, PRState: "open", WorktreePath: "/tmp/wt",
	}
	if st.reason != "" && !params.Force {
		return ipc.CloseRunResult{Run: run, NeedsForce: true, KeepReason: st.reason}, nil
	}
	run.Status = model.RunAwaitingMerge
	run.StatusMsg = "PR #58 open · waiting for human review"
	return ipc.CloseRunResult{Run: run}, nil
}

func releaseModel(t *testing.T) (*Model, *fakeDaemon) {
	t.Helper()
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabAgents
	run := &m.runs[0]
	run.Task, run.ReviewMethod, run.MergePolicy = model.TaskImplement, model.ReviewSelf, model.MergeHuman
	run.WorktreePath = "/tmp/wt-42"
	run.Status, run.PRNumber, run.PRState = model.RunIdle, 58, "open"
	selectAgentByID(t, m, run.ID)
	return m, daemon
}

func TestCloseOfHumanReviewRunOffersToKeepTracking(t *testing.T) {
	m, daemon := releaseModel(t)
	sendKey(m, "x")
	view := viewText(m)
	for _, want := range []string{"close agent?", "PR #58 is open and waiting for human review.", "↵ close agent", " d  Close agent and stop tracking PR", "esc cancel"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in:\n%s", want, view)
		}
	}
	sendKey(m, "esc")
	if m.releaseConfirm != nil || len(daemon.closedCalls()) != 0 || len(daemon.sessionState().releases.calls) != 0 {
		t.Fatal("esc must change nothing")
	}

	sendKey(m, "x")
	pumpCmd(m, sendKey(m, "enter"))
	calls := daemon.sessionState().releases.calls
	if len(calls) != 1 || calls[0].Force || len(daemon.closedCalls()) != 0 {
		t.Fatalf("enter must release, got %+v and closes %+v", calls, daemon.closedCalls())
	}
	if !strings.Contains(m.toastText, "tracking PR #58") {
		t.Fatalf("toast = %q", m.toastText)
	}
}

func TestStopTrackingClosesTheRun(t *testing.T) {
	m, daemon := releaseModel(t)
	sendKey(m, "x")
	pumpCmd(m, sendKey(m, "d"))
	if calls := daemon.closedCalls(); len(calls) != 1 || calls[0].force {
		t.Fatalf("got %+v", calls)
	}
}

func TestReleaseWithUnsavedWorkAsksAgainWithoutDiscarding(t *testing.T) {
	m, daemon := releaseModel(t)
	daemon.sessionState().releases.reason = "uncommitted changes"
	sendKey(m, "x")
	pumpCmd(m, sendKey(m, "enter"))
	if view := viewText(m); !strings.Contains(view, "Worktree has uncommitted changes") || strings.Contains(view, "discard") {
		t.Fatalf("view:\n%s", view)
	}
	pumpCmd(m, sendKey(m, "enter"))
	if calls := daemon.sessionState().releases.calls; len(calls) != 2 || !calls[1].Force {
		t.Fatalf("got %+v", calls)
	}
}

func TestAwaitingMergeRunKeepsTrackingByDefault(t *testing.T) {
	m, daemon := releaseModel(t)
	m.runs[0].Status = model.RunAwaitingMerge
	selectAgentByID(t, m, m.runs[0].ID)
	if view := viewText(m); !strings.Contains(view, "u resume · x close") {
		t.Fatalf("expected resume and close hints:\n%s", view)
	}
	sendKey(m, "x")
	if !strings.Contains(viewText(m), "stop tracking PR?") {
		t.Fatalf("view:\n%s", viewText(m))
	}
	sendKey(m, "x")
	if m.releaseConfirm == nil {
		t.Fatal("a second x must not dismiss or confirm")
	}
	sendKey(m, "enter")
	if m.releaseConfirm != nil || len(daemon.closedCalls()) != 0 {
		t.Fatal("enter must keep tracking")
	}
	sendKey(m, "x")
	pumpCmd(m, sendKey(m, "d"))
	if len(daemon.closedCalls()) != 1 {
		t.Fatal("d must stop tracking")
	}
}

func TestYoloRunClosesWithoutTheReleaseDialog(t *testing.T) {
	m, daemon := releaseModel(t)
	m.runs[0].MergePolicy = model.MergeYolo
	pumpCmd(m, sendKey(m, "x"))
	if m.releaseConfirm != nil || len(daemon.closedCalls()) != 1 {
		t.Fatal("expected the usual close")
	}
}

func TestAwaitingMergeHasItsOwnGroupUnlessThePRHasAProblem(t *testing.T) {
	now := time.Now()
	run := model.Run{ID: "r", Status: model.RunAwaitingMerge, PRNumber: 58, StatusMsg: "PR #58 open · waiting for human review", UpdatedAt: now}
	if g, ok := agentGroupOf(run, now); !ok || g != groupAwaitingMerge {
		t.Fatalf("got group %d", g)
	}
	run.PRProblem = "PR #58 has failing CI checks: verify"
	if g, _ := agentGroupOf(run, now); g != groupNeedsYou {
		t.Fatalf("failing checks must need the user, got group %d", g)
	}
}

func TestInboxCloseOffersToKeepTracking(t *testing.T) {
	m, daemon := releaseModel(t)
	m.syncInbox(false)
	m.jumpToInbox()
	m.selectInboxRun(m.runs[0].ID)
	sendKey(m, "x")
	if m.releaseConfirm == nil || len(daemon.closedCalls()) != 0 {
		t.Fatalf("expected the release dialog from the inbox:\n%s", viewText(m))
	}
}
