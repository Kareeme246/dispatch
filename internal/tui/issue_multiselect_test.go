package tui

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
	xansi "github.com/charmbracelet/x/ansi"
)

func setupIssuesTabModel(t *testing.T) (*Model, *fakeDaemon) {
	t.Helper()
	m, daemon, _, _ := newTestHarnessModel(t)
	m.width = 128
	m.height = 38
	m.selectedProjectName = "alpha"
	m.activePane = paneMain
	m.mainTab = tabIssues
	m.issuesProject = "alpha"
	m.issues = []model.Issue{
		{Source: "linear", ID: "OFF-19", Title: "Multi-issue dispatch", State: "Todo"},
		{Source: "linear", ID: "OFF-20", Title: "Split view review", State: "Todo"},
		{Source: "github", ID: "42", Title: "CLI flags follow-up", State: "open"},
	}
	m.issueCursor = 0
	return m, daemon
}

func TestIssuesTabMultiSelectToggleOrderEscClearAndProjectScope(t *testing.T) {
	m, _ := setupIssuesTabModel(t)

	sendKey(m, " ")
	if got := m.selectedIssueCount(); got != 1 {
		t.Fatalf("expected 1 selected issue after space, got %d", got)
	}

	sendKey(m, "j")
	sendKey(m, "j")
	sendKey(m, "space")
	sel := m.selectedIssuesForCurrentProject()
	if len(sel) != 2 || sel[0].ID != "OFF-19" || sel[1].ID != "42" {
		t.Fatalf("expected selection order [OFF-19, 42], got %+v", sel)
	}

	plain := viewText(m)
	for _, want := range []string{
		"2 selected",
		"Space toggle",
		"d dispatch",
		"Esc clear",
		"✓",
		"·",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("expected %q in multi-select issues view:\n%s", want, plain)
		}
	}

	sendKey(m, "space")
	if got := m.selectedIssueCount(); got != 1 {
		t.Fatalf("expected toggling current issue again to unselect it, got %d", got)
	}

	sendKey(m, "space")
	if got := m.selectedIssueCount(); got != 2 {
		t.Fatalf("expected 2 selected issues before Esc, got %d", got)
	}

	sendKey(m, "esc")
	if got := m.selectedIssueCount(); got != 0 {
		t.Fatalf("expected Esc to clear multi-selection first, got %d", got)
	}
	if m.activePane != paneMain {
		t.Fatalf("expected Esc clearing selection to stay in paneMain, got %v", m.activePane)
	}

	sendKey(m, "esc")
	if m.activePane != paneProjects {
		t.Fatalf("expected second Esc to return focus to paneProjects, got %v", m.activePane)
	}
}

func TestMultiIssueWizardDispatchClearsSelectionAndPreservesSingleIssue(t *testing.T) {
	m, daemon := setupIssuesTabModel(t)

	sendKey(m, "d")
	if m.wizard == nil || len(m.wizard.issues) != 1 || m.wizard.req.IssueID != "OFF-19" || len(m.wizard.req.Issues) != 0 {
		t.Fatalf("expected single-issue dispatch when 0 issues selected, got wizard=%+v", m.wizard)
	}
	sendKey(m, "esc")
	if m.wizard != nil {
		t.Fatalf("expected Esc to cancel wizard")
	}

	sendKey(m, "space")
	sendKey(m, "j")
	sendKey(m, "space")
	sendKey(m, "j")
	sendKey(m, "space")
	if m.selectedIssueCount() != 3 {
		t.Fatalf("expected 3 selected issues, got %d", m.selectedIssueCount())
	}

	sendKey(m, "d")
	if m.wizard == nil {
		t.Fatalf("expected multi-issue dispatch wizard to open")
	}
	if len(m.wizard.issues) != 3 {
		t.Fatalf("expected 3 issues in wizard, got %d", len(m.wizard.issues))
	}

	wizardView := viewText(m)
	for _, want := range []string{
		"dispatch · 3 issues (OFF-19 +2) · alpha",
		"3 issues",
		"1. (linear) OFF-19",
		"2. (linear) OFF-20",
		"3. (github) gh#42",
		"linear:OFF-19 --issue linear:OFF-20 --issue github:42",
	} {
		if !strings.Contains(wizardView, want) {
			t.Fatalf("expected %q in multi-issue wizard view:\n%s", want, wizardView)
		}
	}
	if cliPreview := formatDispatchCLI(m.wizard.previewRequest()); !strings.Contains(cliPreview, "--issue linear:OFF-19 --issue linear:OFF-20 --issue github:42") {
		t.Fatalf("unexpected multi-issue CLI preview: %s", cliPreview)
	}

	sendKey(m, "2")
	sendKey(m, "enter")
	sendKey(m, "1")
	sendKey(m, "1")
	sendKey(m, "1")
	sendKey(m, "1")
	sendKey(m, "1")
	sendKey(m, "1")
	cmd := sendKey(m, "1")
	pumpCmd(m, cmd)

	if len(daemon.startedReqs) != 1 {
		t.Fatalf("expected 1 dispatched run, got %d", len(daemon.startedReqs))
	}
	req := daemon.startedReqs[0]
	if req.Source != "linear" || req.IssueID != "OFF-19" || len(req.Issues) != 3 {
		t.Fatalf("unexpected dispatched request: %+v", req)
	}
	if req.Issues[0].ID != "OFF-19" || req.Issues[1].ID != "OFF-20" || req.Issues[2].Source != "github" || req.Issues[2].ID != "42" {
		t.Fatalf("unexpected dispatched request issues: %+v", req.Issues)
	}
	if m.selectedIssueCount() != 0 {
		t.Fatalf("expected project selection cleared after successful dispatch, got %d", m.selectedIssueCount())
	}
}

func TestMultiIssueBadgesInAgentsListHistoryAndRunDetailView(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 38
	m.selectedProjectName = "alpha"
	m.activePane = paneMain
	m.mainTab = tabAgents

	multiRun := model.Run{
		ID:         "run-multi-tui",
		Project:    "alpha",
		Source:     "linear",
		IssueID:    "OFF-19",
		IssueTitle: "Multi-issue dispatch",
		Issues: []model.RunIssue{
			{Source: "linear", ID: "OFF-19", Title: "Multi-issue dispatch"},
			{Source: "linear", ID: "OFF-20", Title: "Split view review"},
			{Source: "github", ID: "42", Title: "CLI flags follow-up"},
		},
		Task:      model.TaskImplement,
		Harness:   "claude",
		Status:    model.RunWorking,
		StatusMsg: "running on local",
	}
	m.runs = []model.Run{multiRun}

	agentsText := viewText(m)
	if !strings.Contains(agentsText, "OFF-19 +2") {
		t.Fatalf("expected OFF-19 +2 badge in Agents tab:\n%s", agentsText)
	}

	m.openRunDetail(multiRun, "")
	detailText := viewText(m)
	for _, want := range []string{
		"OFF-19 +2",
		"◆ ISSUES (3)",
		"OFF-19 (linear)",
		"Multi-issue dispatch",
		"OFF-20 (linear)",
		"Split view review",
		"gh#42 (github)",
		"CLI flags follow-up",
	} {
		if !strings.Contains(detailText, want) {
			t.Fatalf("expected %q in multi-issue runDetailView:\n%s", want, detailText)
		}
	}

	st := defaultStyles()
	km := defaultKeyMap()
	for _, width := range []int{40, 80, 120} {
		lines := m.runDetail.render(st, km, width, 28, "⠋")
		for i, line := range lines {
			if w := lipgloss.Width(line); w > width {
				t.Fatalf("multi-issue runDetailView width=%d line %d overflowed (%d > %d): %q", width, i, w, width, xansi.Strip(line))
			}
		}
	}
}
