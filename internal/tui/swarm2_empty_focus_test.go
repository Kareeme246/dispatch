package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestEmptyStatesWrapCleanly(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	m.activePane = paneMain
	m.runs = nil

	m.mainTab = tabAgents
	agentsFlat := mainPaneFlat(m)
	for _, want := range []string{
		"No agents running for alpha.",
		"or start an agent without one.",
		"+ new agent",
	} {
		if !strings.Contains(agentsFlat, want) {
			t.Fatalf("expected %q in empty Agents copy, got %q", want, agentsFlat)
		}
	}

	m.mainTab = tabHistory
	historyFlat := mainPaneFlat(m)
	for _, want := range []string{
		"No past runs for alpha.",
		"Delivered, failed and cancelled runs land here.",
	} {
		if !strings.Contains(historyFlat, want) {
			t.Fatalf("expected %q in empty History copy, got %q", want, historyFlat)
		}
	}

	m.clearProjectSelection()
	m.mainTab = tabHistory
	overviewFlat := mainPaneFlat(m)
	if !strings.Contains(overviewFlat, "No past runs yet. Delivered, failed and cancelled runs land here.") {
		t.Fatalf("expected wrapped overview empty History copy, got %q", overviewFlat)
	}
	if strings.Contains(overviewFlat, "of…") || strings.Contains(overviewFlat, "here…") {
		t.Fatalf("empty History copy was truncated: %q", overviewFlat)
	}
}

func TestFilterKeyIsRemovedAndProjectScopeIsStrict(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.activePane = paneMain

	for _, tab := range []mainTab{tabAgents, tabHistory} {
		m.mainTab = tab
		sendKey(m, "f")
		if strings.Contains(mainPaneFlat(m), "all projects") || strings.Contains(mainPaneFlat(m), "this project") {
			t.Fatalf("tab %v header must not advertise removed filter key:\n%s", tab, mainPaneFlat(m))
		}
	}
	m.mainTab = tabAgents
	for _, r := range m.visibleRuns() {
		if r.Project != "alpha" {
			t.Fatalf("project view must only show alpha runs, got %s (%s)", r.ID, r.Project)
		}
	}
	m.clearProjectSelection()
	if len(m.visibleRuns()) != 3 {
		t.Fatalf("global overview must show all 3 runs, got %d", len(m.visibleRuns()))
	}
}

func TestFailedRunsHaveTheirOwnRedGroup(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	finished := time.Now().Add(-time.Hour)
	done := model.Run{
		ID: "run-done", Project: "alpha", Source: "github", IssueID: "7",
		IssueTitle: "Done run", Status: model.RunFinished, StatusMsg: "delivered", FinishedAt: &finished,
	}
	failed := model.Run{
		ID: "run-failed", Project: "alpha", Source: "github", IssueID: "8",
		IssueTitle: "Broken run", Status: model.RunFailed, StatusMsg: "clone failed", FinishedAt: &finished,
	}
	m.runs = []model.Run{done, failed}
	m.activePane = paneMain
	m.mainTab = tabAgents
	view := viewText(m)
	last := -1
	for _, want := range []string{"FAILED · last 24h 1", "Broken run", "clone failed", "DONE · last 24h 1", "Done run"} {
		at := strings.Index(view, want)
		if at <= last {
			t.Fatalf("%q is missing or out of order:\n%s", want, view)
		}
		last = at
	}
	if strings.Contains(view, "ago") {
		t.Fatalf("the age is shown twice:\n%s", view)
	}
	red := m.styles.errorLine.GetForeground()
	if got := m.styles.groupStyle(groupFailed).GetForeground(); got != red || got == m.styles.groupStyle(groupDone).GetForeground() {
		t.Fatalf("the failed group is %v, want %v", got, red)
	}
	m.runs = []model.Run{done}
	if view := viewText(m); strings.Contains(view, "FAILED") {
		t.Fatalf("an empty failed group is shown:\n%s", view)
	}
}

func TestCancelledRunDetailIsNeutralUnlessItHasRealErrorFields(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	run := model.Run{
		ID: "run-cancel", Project: "alpha", Source: "github", IssueID: "88",
		IssueTitle: "Cancel me", Status: model.RunCancelled, StatusMsg: "cancelled by user",
	}
	m.openRunDetail(run, "")
	flat := mainPaneFlat(m)
	for _, want := range []string{"cancelled", "↳ cancelled by user"} {
		if !strings.Contains(flat, want) {
			t.Fatalf("expected %q in cancelled detail:\n%s", want, flat)
		}
	}
	if strings.Contains(flat, "▲ ERROR") || strings.Contains(flat, "copy error") {
		t.Fatalf("plain cancelled run must not render as an error:\n%s", flat)
	}
	if m.runDetail == nil || m.runDetail.hasErrorSection() || m.runDetail.errorText() != "" {
		t.Fatalf("expected no error section for plain cancel")
	}

	withErr := run
	withErr.ErrorMsg = "cancel hook failed"
	m.openRunDetail(withErr, "")
	flat = mainPaneFlat(m)
	if !strings.Contains(flat, "▲ ERROR") || !strings.Contains(flat, "cancel hook failed") {
		t.Fatalf("cancelled run with ErrorMsg should show error section:\n%s", flat)
	}

	code := 3
	withCode := run
	withCode.ExitCode = &code
	m.openRunDetail(withCode, "")
	if m.runDetail == nil || !m.runDetail.hasErrorSection() {
		t.Fatal("cancelled run with exit code should show error section")
	}
	if flat := mainPaneFlat(m); !strings.Contains(flat, "Exit code: 3") {
		t.Fatalf("expected exit code in diagnostic section:\n%s", flat)
	}
}

func TestProjectInfoRecomputesCountsAtRenderTime(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.activePane = paneProjects
	m.projectCursor = 2
	sendKey(m, "i")
	if m.projectInfo == nil {
		t.Fatal("expected project info view")
	}
	if flat := mainPaneFlat(m); !strings.Contains(flat, "2 active · 0 queued · 2 total") {
		t.Fatalf("unexpected initial project counts:\n%s", flat)
	}
	m.runs = []model.Run{
		{ID: "new-q", Project: "alpha", Status: model.RunQueued},
		{ID: "new-w", Project: "alpha", Status: model.RunWorking},
	}
	if flat := mainPaneFlat(m); !strings.Contains(flat, "1 active · 1 queued · 2 total") {
		t.Fatalf("expected counts recomputed from current runs at render time:\n%s", flat)
	}
}

func TestFocusedRunThatDisappearsClosesDetailWithToast(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	run, ok := m.findRunByID("run-1")
	if !ok {
		t.Fatal("missing harness run-1")
	}
	m.openRunDetail(run, "")
	if m.runDetail == nil {
		t.Fatal("expected run detail open")
	}
	m.Update(snapshotLoadedMsg{snapshot: ipc.StateSnapshot{Runs: []model.Run{{
		ID: "run-other", Project: "alpha", Status: model.RunWorking,
	}}}})
	if m.runDetail != nil {
		t.Fatal("expected run detail to close when focused run disappears")
	}
	if !strings.Contains(m.toastText, "Run run-1 no longer exists") {
		t.Fatalf("expected disappearance toast, got %q", m.toastText)
	}
}

func TestZeroExitCodeDoesNotTriggerRunDetailErrorSection(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})

	zero := 0
	for _, tc := range []struct {
		name   string
		status model.RunStatus
		msg    string
	}{
		{name: "finished", status: model.RunFinished, msg: "delivered: PR #12 merged"},
		{name: "cancelled", status: model.RunCancelled, msg: "cancelled by user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := model.Run{
				ID: "run-zero-" + tc.name, Project: "alpha", Source: "github", IssueID: "12",
				IssueTitle: "Clean exit", Status: tc.status, StatusMsg: tc.msg, ExitCode: &zero,
			}
			m.openRunDetail(run, "")
			if m.runDetail == nil || m.runDetail.hasErrorSection() || m.runDetail.errorText() != "" {
				t.Fatalf("%s with exit code 0 must not have error section (hasErr=%v errText=%q)", tc.name, m.runDetail.hasErrorSection(), m.runDetail.errorText())
			}
			flat := mainPaneFlat(m)
			for _, unwanted := range []string{"▲ ERROR", "Exit code: 0", "error below", "copy error"} {
				if strings.Contains(flat, unwanted) {
					t.Fatalf("%s with exit code 0 must not render %q:\n%s", tc.name, unwanted, flat)
				}
			}
		})
	}

	failedWithZero := model.Run{
		ID: "run-failed-zero", Project: "alpha", Source: "github", IssueID: "13",
		IssueTitle: "Failed with zero code", Status: model.RunFailed, ErrorMsg: "hook failed", ExitCode: &zero,
	}
	m.openRunDetail(failedWithZero, "")
	if m.runDetail == nil || !m.runDetail.hasErrorSection() {
		t.Fatal("failed run with ErrorMsg must still show error section")
	}
	if strings.Contains(m.runDetail.errorText(), "Exit code: 0") || strings.Contains(mainPaneFlat(m), "Exit code: 0") {
		t.Fatalf("zero exit code must not be formatted as diagnostic error: errText=%q view=%q", m.runDetail.errorText(), mainPaneFlat(m))
	}
}

func TestEmptyRunsCopyMatchesAllProjectsFilter(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.activePane = paneMain
	m.runs = nil
	m.clearProjectSelection()

	m.mainTab = tabHistory
	historyFlat := mainPaneFlat(m)
	if !strings.Contains(historyFlat, "No past runs yet.") || strings.Contains(historyFlat, "for alpha") {
		t.Fatalf("global overview empty History must not claim project scope, got %q", historyFlat)
	}

	m.mainTab = tabAgents
	agentsFlat := mainPaneFlat(m)
	if !strings.Contains(agentsFlat, "No agents running.") || strings.Contains(agentsFlat, "for alpha") {
		t.Fatalf("global overview empty Agents must not claim project scope, got %q", agentsFlat)
	}
}

func TestRunTransitionToastLabelsActualStatus(t *testing.T) {
	cases := []struct {
		name      string
		next      model.Run
		wantToast string
		wantErr   bool
	}{
		{
			name:      "finished with message",
			next:      model.Run{ID: "r1", Project: "alpha", Source: "github", IssueID: "7", Status: model.RunFinished, StatusMsg: "delivered: PR #8 merged"},
			wantToast: "gh#7 finished: delivered: PR #8 merged - also in History",
			wantErr:   false,
		},
		{
			name:      "finished without message",
			next:      model.Run{ID: "r1", Project: "alpha", Source: "github", IssueID: "7", Status: model.RunFinished},
			wantToast: "gh#7 finished - also in History",
			wantErr:   false,
		},
		{
			name:      "failed with status message",
			next:      model.Run{ID: "r1", Project: "alpha", Source: "github", IssueID: "7", Status: model.RunFailed, StatusMsg: "build failed"},
			wantToast: "gh#7 failed: build failed - also in History",
			wantErr:   true,
		},
		{
			name:      "failed falling back to error message",
			next:      model.Run{ID: "r1", Project: "alpha", Source: "github", IssueID: "7", Status: model.RunFailed, ErrorMsg: "exit status 1"},
			wantToast: "gh#7 failed: exit status 1 - also in History",
			wantErr:   true,
		},
		{
			name:      "failed without messages",
			next:      model.Run{ID: "r1", Project: "alpha", Source: "github", IssueID: "7", Status: model.RunFailed},
			wantToast: "gh#7 failed - also in History",
			wantErr:   true,
		},
		{
			name:      "cancelled with message",
			next:      model.Run{ID: "r1", Project: "alpha", Source: "github", IssueID: "7", Status: model.RunCancelled, StatusMsg: "cancelled by user"},
			wantToast: "gh#7 cancelled: cancelled by user - also in History",
			wantErr:   false,
		},
		{
			name:      "cancelled without message",
			next:      model.Run{ID: "r1", Project: "alpha", Source: "github", IssueID: "7", Status: model.RunCancelled},
			wantToast: "gh#7 cancelled - also in History",
			wantErr:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, _, _, _ := newTestHarnessModel(t)
			m.runs = []model.Run{{ID: "r1", Project: "alpha", Source: "github", IssueID: "7", Status: model.RunWorking}}
			m.toastText = ""
			m.toastErr = false
			m.upsertRun(tc.next)
			if m.toastText != tc.wantToast || m.toastErr != tc.wantErr {
				t.Fatalf("got toast=(%q, err=%v), want (%q, err=%v)", m.toastText, m.toastErr, tc.wantToast, tc.wantErr)
			}
		})
	}
}
