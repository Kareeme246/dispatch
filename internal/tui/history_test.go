package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

func runIDs(runs []model.Run) []string {
	ids := make([]string, len(runs))
	for i, r := range runs {
		ids[i] = r.ID
	}
	return ids
}

func TestEndedRunsMoveFromAgentsToHistory(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabAgents
	m.filterAgentsByProject = false
	m.upsertRun(model.Run{ID: "run-done", Project: "alpha", Source: "github", IssueID: "7", Status: model.RunWorking})
	selectAgentByID(t, m, "run-done")

	ended := time.Now().Add(-3 * time.Hour)
	m.upsertRun(model.Run{ID: "run-done", Project: "alpha", Source: "github", IssueID: "7", Status: model.RunFinished, StatusMsg: "delivered: PR #8 merged", FinishedAt: &ended})
	if slices.Contains(runIDs(m.liveRuns()), "run-done") {
		t.Fatalf("expected a delivered run to leave the live Agents list")
	}
	if !strings.Contains(m.toastText, "gh#7 finished: delivered: PR #8 merged - moved to History") || m.toastErr {
		t.Fatalf("expected a toast pointing at History, got err=%v %q", m.toastErr, m.toastText)
	}

	m.selectMainTab(tabHistory)
	view := viewText(m)
	for _, want := range []string{"[History]", "gh#7", "delivered: PR #8 merged · 3h ago"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q on the History tab:\n%s", want, view)
		}
	}
	selectAgentByID(t, m, "run-done")
	sendKey(m, "enter")
	if m.runDetail == nil || m.runDetail.run.ID != "run-done" {
		t.Fatalf("expected Enter on a past run to show its details")
	}
	sendKey(m, "esc")

	m.upsertRun(model.Run{ID: "run-done", Project: "alpha", Source: "github", IssueID: "7", Status: model.RunWorking})
	if !slices.Contains(runIDs(m.liveRuns()), "run-done") || slices.Contains(runIDs(m.historyRuns()), "run-done") {
		t.Fatalf("expected a resumed run back on the Agents tab and off History")
	}
}

func TestParkedRunsStayOnAgentsWithResumeAndCleanup(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabAgents
	m.filterAgentsByProject = false
	m.upsertRun(model.Run{ID: "run-parked", Project: "alpha", Source: "github", IssueID: "9", Status: model.RunParked,
		StatusMsg: "Rex terminal closed · worktree kept", WorktreePath: "/tmp/wt-9", RexSessionID: "sess-9"})
	selectAgentByID(t, m, "run-parked")

	view := viewText(m)
	for _, want := range []string{"‖", "Rex terminal closed · worktree kept", "u resume · x clean up"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q for a parked run:\n%s", want, view)
		}
	}
	if m.agentsTabLabel() != "[Agents (3)]" {
		t.Fatalf("expected parked runs not to count as running agents, got %q", m.agentsTabLabel())
	}

	sendKey(m, "enter")
	if m.runDetail == nil || len(daemon.focusedIDs) != 0 {
		t.Fatalf("expected Enter on a parked run to show details instead of focusing a gone block, focused=%v", daemon.focusedIDs)
	}
	sendKey(m, "esc")

	sendKey(m, "b")
	if len(daemon.focusedIDs) != 0 || !strings.Contains(m.toastText, "no live Rex block") {
		t.Fatalf("expected b to refuse a parked run, got focused=%v toast=%q", daemon.focusedIDs, m.toastText)
	}

	pumpCmd(m, sendKey(m, "x"))
	if len(daemon.cleanedIDs) != 1 || daemon.cleanedIDs[0] != "run-parked" || len(daemon.cancelledIDs) != 0 {
		t.Fatalf("expected x on a parked run to clean up its worktree, cleaned=%v cancelled=%v", daemon.cleanedIDs, daemon.cancelledIDs)
	}
}
