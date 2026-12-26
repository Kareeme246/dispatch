package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func customFilterKeyModel(t *testing.T) *Model {
	t.Helper()
	m, _, _, _ := newTestHarnessModel(t)
	keysPath := filepath.Join(t.TempDir(), "keys.toml")
	if err := os.WriteFile(keysPath, []byte("[keys.main]\nF = \"toggle_filter\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	km, warnings := loadKeyMap(keysPath)
	if len(warnings) != 0 {
		t.Fatalf("unexpected key warnings: %v", warnings)
	}
	m.keys = km
	return m
}

func TestEmptyStatesWrapAndDeriveFilterKey(t *testing.T) {
	m := customFilterKeyModel(t)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	m.activePane = paneMain
	m.runs = nil

	m.mainTab = tabAgents
	agentsFlat := mainPaneFlat(m)
	for _, want := range []string{
		"No agents running for alpha.",
		"or press c to start one without an issue.",
		"Press F to show all projects.",
	} {
		if !strings.Contains(agentsFlat, want) {
			t.Fatalf("expected %q in empty Agents copy, got %q", want, agentsFlat)
		}
	}

	m.mainTab = tabHistory
	historyFlat := mainPaneFlat(m)
	for _, want := range []string{
		"No past runs for alpha.",
		"Press F to show all projects.",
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

func TestFilterKeyIsGatedAndAdvertisedOnAgentsAndHistory(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.activePane = paneMain

	m.mainTab = tabIssues
	m.filterAgentsByProject = true
	m.toastText = ""
	sendKey(m, "f")
	if !m.filterAgentsByProject {
		t.Fatal("f must not toggle filter on Issues tab")
	}
	if strings.Contains(m.toastText, "Agents filter") {
		t.Fatalf("f on Issues must not toast about Agents filter: %q", m.toastText)
	}
	if strings.Contains(mainPaneFlat(m), "f filter") {
		t.Fatalf("Issues header must not advertise filter key:\n%s", mainPaneFlat(m))
	}

	for _, tab := range []mainTab{tabAgents, tabHistory} {
		m.mainTab = tab
		m.filterAgentsByProject = true
		if !strings.Contains(mainPaneFlat(m), "f filter") {
			t.Fatalf("tab %v header should advertise f filter:\n%s", tab, mainPaneFlat(m))
		}
		sendKey(m, "f")
		if m.filterAgentsByProject {
			t.Fatalf("tab %v: f should toggle filter off", tab)
		}
		if !strings.Contains(m.toastText, "Agents filter: all projects") {
			t.Fatalf("tab %v: unexpected toast %q", tab, m.toastText)
		}
	}
}

func TestDoneGroupTitleNamesFailedRuns(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	finished := time.Now().Add(-time.Hour)
	m.runs = []model.Run{{
		ID: "run-done", Project: "alpha", Source: "github", IssueID: "7",
		IssueTitle: "Done run", Status: model.RunFinished, StatusMsg: "delivered",
		FinishedAt: &finished,
	}}
	m.activePane = paneMain
	m.mainTab = tabAgents
	if view := viewText(m); !strings.Contains(view, "DONE / FAILED · last 24h") {
		t.Fatalf("expected renamed DONE group title:\n%s", view)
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
	m.projectCursor = 1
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
