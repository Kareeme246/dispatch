package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func withDispatchSource(m *Model, st *store.Store) {
	m.issueProviders = append(m.issueProviders, issues.NewRegistry(issues.NewDispatchProvider(st)).All()...)
}

func typeText(m *Model, text string) {
	for _, r := range text {
		sendKey(m, string(r))
	}
}

func TestNewAgentWizardCollectsIssueContextAndDispatches(t *testing.T) {
	m, daemon, _, st := newTestHarnessModel(t)
	withDispatchSource(m, st)
	m.activePane = paneMain
	m.mainTab = tabAgents

	sendKey(m, "c")
	if m.wizard == nil || !m.wizard.newIssue || m.wizard.currentStep() != stepIssue {
		t.Fatalf("expected c to open the wizard on the issue step")
	}

	sendKey(m, "enter")
	if m.wizard.currentStep() != stepIssue || m.wizard.issueErr == "" {
		t.Fatalf("expected an empty title to be refused")
	}

	typeText(m, "Bump lipgloss q")
	if got := m.wizard.titleInput.Value(); got != "Bump lipgloss q" {
		t.Fatalf("expected letters like q typed into the title, got %q", got)
	}
	view := viewText(m)
	for _, want := range []string{"dispatch · new issue · alpha", "title", "description (optional)", "◈ new issue · Dispatch", "Bump lipgloss q"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected the issue step to show %q, got:\n%s", want, view)
		}
	}
	if strings.Contains(view, "switch field") {
		t.Fatalf("expected no inline hint line in the issue step")
	}

	sendKey(m, "enter")
	if !m.wizard.bodyFocus || m.wizard.currentStep() != stepIssue {
		t.Fatalf("expected Enter on the title to move to the description")
	}
	typeText(m, "Fix widths")
	m.Update(tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	typeText(m, "Keep colors")
	if got := m.wizard.bodyInput.Value(); got != "Fix widths\nKeep colors" {
		t.Fatalf("expected ctrl+j to insert a newline, got %q", got)
	}

	sendKey(m, "enter")
	if m.wizard.currentStep() != stepTask {
		t.Fatalf("expected Enter on the description to continue to the task step, got %v", m.wizard.currentStep())
	}
	sendKey(m, "q")
	if m.wizard.currentStep() != stepIssue || m.wizard.titleInput.Value() != "Bump lipgloss q" {
		t.Fatalf("expected q to go back to the issue step with the title kept")
	}
	if !m.wizard.bodyFocus {
		t.Fatalf("expected going back to restore focus on the description")
	}
	sendKey(m, "enter")
	if m.wizard.currentStep() != stepTask {
		t.Fatalf("expected Enter to continue again, got %v", m.wizard.currentStep())
	}

	sendKey(m, "2")
	if m.wizard.currentStep() != stepContext || m.wizard.contextInput.Value() != "" {
		t.Fatalf("expected an empty context step separate from the description, got %v", m.wizard.currentStep())
	}
	typeText(m, "Ask before renaming")
	sendKey(m, "enter")
	for _, k := range []string{"1", "1", "3", "1", "1", "2", "1"} {
		sendKey(m, k)
	}
	finalCmd := approveDispatch(t, m, "1")
	if m.wizard == nil || !m.wizard.submitting {
		t.Fatalf("expected the wizard to stay open while dispatch is pending")
	}
	pumpCmd(m, finalCmd)
	if m.wizard != nil {
		t.Fatalf("expected the wizard closed after dispatch succeeded")
	}

	if len(daemon.startedReqs) != 1 {
		t.Fatalf("expected one StartRun call, got %d", len(daemon.startedReqs))
	}
	got := daemon.startedReqs[0]
	if got.IssueID != "" || got.Source != "" || got.NewIssue == nil {
		t.Fatalf("expected a new-issue request, got %+v", got)
	}
	if got.NewIssue.Title != "Bump lipgloss q" || got.NewIssue.Body != "Fix widths\nKeep colors" {
		t.Fatalf("unexpected draft %+v", got.NewIssue)
	}
	if got.Project != "alpha" || got.Context != "Ask before renaming" || got.Task != model.TaskImplement || !strings.HasPrefix(got.IdempotencyKey, "tui-new-issue-") {
		t.Fatalf("unexpected request %+v", got)
	}
	if !strings.Contains(m.toastCLI, `--title "Bump lipgloss q"`) || !strings.Contains(m.toastCLI, `--body $'Fix widths\nKeep colors'`) {
		t.Fatalf("expected the CLI preview to show --title and --body, got %q", m.toastCLI)
	}
}

func TestNewAgentWizardEscCancelsAndNeedsAProject(t *testing.T) {
	m, daemon, _, st := newTestHarnessModel(t)
	withDispatchSource(m, st)
	m.activePane = paneMain
	m.mainTab = tabIssues

	sendKey(m, "c")
	typeText(m, "draft")
	sendKey(m, "esc")
	if m.wizard != nil || len(daemon.startedReqs) != 0 {
		t.Fatalf("expected Esc to cancel without dispatching")
	}

	m.clearProjectSelection()
	sendKey(m, "c")
	if m.wizard != nil || !m.toastErr {
		t.Fatalf("expected c without a project to explain instead of opening the wizard")
	}
}

func TestDispatchIssuesListAndCloseFromIssuesTab(t *testing.T) {
	m, daemon, _, st := newTestHarnessModel(t)
	withDispatchSource(m, st)
	issue, err := st.CreateIssue("alpha", model.IssueDraft{Title: "Bump lipgloss"}, "kareem")
	if err != nil {
		t.Fatalf("create issue: %v", err)
	}
	pumpCmd(m, m.refreshDispatchIssuesCmd("alpha"))
	m.activePane = paneMain
	m.mainTab = tabIssues

	idx := -1
	for i, it := range m.issues {
		if it.Source == model.SourceDispatch && it.ID == issue.ID {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatalf("expected the dispatch issue in the issues list, got %+v", m.issues)
	}
	if view := viewText(m); !strings.Contains(view, "◈ D-1") {
		t.Fatalf("expected a ◈ D-1 row, got:\n%s", view)
	}

	m.issueCursor = 0
	sendKey(m, "x")
	if !m.toastErr || len(daemon.cancelledIDs) != 0 {
		t.Fatalf("expected x on a GitHub issue to refuse without touching runs")
	}

	m.issueCursor = idx
	if hints := m.footerHints(); !strings.Contains(hints, "x close") || strings.Contains(hints, "open link") {
		t.Fatalf("expected a close hint for a dispatch issue, got %q", m.footerHints())
	}
	pumpCmd(m, sendKey(m, "x"))
	got, _ := st.GetIssue("alpha", issue.ID)
	if !got.Closed() {
		t.Fatalf("expected x to close the dispatch issue")
	}
	for _, it := range m.issues {
		if it.Source == model.SourceDispatch {
			t.Fatalf("expected the closed issue to leave the open list")
		}
	}
	if !strings.Contains(m.toastCLI, "dispatch issue close D-1 --project alpha") {
		t.Fatalf("expected the CLI equivalent in the toast, got %q", m.toastCLI)
	}
}

func TestDispatchIssueBadgeAndEmptyState(t *testing.T) {
	if got := formatIssueBadge(model.SourceDispatch, "D-4"); got != "D-4" {
		t.Fatalf("expected a bare D-4 badge, got %q", got)
	}
	m, _, _, st := newTestHarnessModel(t)
	m.issueProviders = issues.NewRegistry(issues.NewDispatchProvider(st)).All()
	m.issuesCache = map[string][]model.Issue{}
	m.rebuildIssueList()
	if got := m.emptyIssuesText(); !strings.Contains(got, "Press c to start an agent") || !strings.Contains(got, "connect GitHub or Linear") {
		t.Fatalf("expected an empty state that offers c and source setup, got %q", got)
	}
}

func TestCLIQuoteUsesANSIQuotingForMultilineValues(t *testing.T) {
	if got := cliQuote("it's\nnext"); got != `$'it\'s\nnext'` {
		t.Fatalf("unexpected multi-line quoting %q", got)
	}
	if got := cliQuote("plain words"); got != `"plain words"` {
		t.Fatalf("expected single-line values to keep double quotes, got %q", got)
	}
}

func TestDispatchIssuesInTheEditorAndMultiSelect(t *testing.T) {
	m, daemon, _, st := newTestHarnessModel(t)
	withDispatchSource(m, st)
	m.activePane = paneMain
	m.mainTab = tabIssues

	sendKey(m, "N")
	if m.issueEditor == nil {
		t.Fatalf("expected Shift+N to open the issue editor")
	}
	for i := 0; i < len(m.issueEditor.sources) && m.issueEditor.activeSourceName() != model.SourceDispatch; i++ {
		m.issueEditor.switchSource(1)
	}
	if last := m.issueEditor.sources[len(m.issueEditor.sources)-1]; last.Name() != model.SourceDispatch {
		t.Fatalf("expected Dispatch offered last in the editor, got %s", last.Name())
	}
	typeText(m, "From editor")
	pumpCmd(m, m.issueEditor.submit(false))
	if got, err := st.GetIssue("alpha", "D-1"); err != nil || got.Title != "From editor" {
		t.Fatalf("expected the editor to create D-1, got %+v err=%v", got, err)
	}
	if m.issues[m.issueCursor].ID != "D-1" {
		t.Fatalf("expected the cursor on the created issue, got %+v", m.issues[m.issueCursor])
	}

	sendKey(m, "space")
	for i, it := range m.issues {
		if it.Source != model.SourceDispatch {
			m.issueCursor = i
			break
		}
	}
	sendKey(m, "space")
	m.afterDispatchCmd(model.DispatchRequest{Project: "alpha", NewIssue: &model.IssueDraft{Title: "x"}})
	if m.selectedIssueCount() != 2 {
		t.Fatalf("expected starting a new agent to keep the issue selection, got %d", m.selectedIssueCount())
	}
	pumpCmd(m, sendKey(m, "d"))
	if m.wizard == nil || len(m.wizard.req.Issues) != 2 || m.wizard.req.Issues[0].Source != model.SourceDispatch {
		t.Fatalf("expected a multi-issue wizard led by D-1, got %+v", m.wizard)
	}
	sendKey(m, "esc")
	if len(daemon.startedReqs) != 0 {
		t.Fatalf("expected nothing dispatched")
	}

	m.issueCursor = 0
	for i, it := range m.issues {
		if it.ID == "D-1" {
			m.issueCursor = i
		}
	}
	pumpCmd(m, sendKey(m, "x"))
	if m.selectedIssueCount() != 1 {
		t.Fatalf("expected closing D-1 to drop it from the selection, got %d", m.selectedIssueCount())
	}
}
