package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func (m *Model) openDispatchWizardForIssue(issue model.Issue) tea.Cmd {
	return m.openDispatchWizardForIssues([]model.Issue{issue})
}

func (m *Model) afterDispatchCmd(req model.DispatchRequest) tea.Cmd {
	if req.NewIssue != nil {
		return tea.Batch(m.fetchSnapshotCmd(), m.refreshDispatchIssuesCmd(req.Project))
	}
	m.clearProjectIssueSelection(req.Project)
	return m.fetchSnapshotCmd()
}

func (m *Model) closeSelection() tea.Cmd {
	if m.activePane == paneMain && m.isIssuesTab() {
		return m.closeSelectedDispatchIssue()
	}
	return m.closeSelectedRun()
}

func (m *Model) openNewAgentWizard() tea.Cmd {
	proj, ok := m.selectedProject()
	if !ok {
		m.setToast("Select a project to start an agent in", true)
		return nil
	}
	if m.harnessReg != nil {
		m.harnesses = m.harnessReg.DetectLocal(context.Background())
	}
	m.closeFocusView()
	m.activePane = paneMain
	w := newIssueWizard(m.cfg, proj, m.harnesses, m.hosts, m.harnessReg)
	w.keys = m.keys
	w.draftStore = m.store
	w.restoreDraftFromStore()
	m.wizard = w
	return m.wizard.focusIssueField(false)
}

func (m *Model) closeSelectedDispatchIssue() tea.Cmd {
	if m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		m.setToast("No issue selected", true)
		return nil
	}
	issue := m.issues[m.issueCursor]
	if !issues.IsInternal(issue.Source) {
		m.setToast(fmt.Sprintf("Only dispatch issues close here; close %s in %s", formatIssueBadge(issue.Source, issue.ID), m.sourceDisplayName(issue.Source)), true)
		return nil
	}
	proj, ok := m.selectedProject()
	if !ok || m.store == nil {
		m.setToast("State store unavailable", true)
		return nil
	}
	closed, err := m.store.SetIssueState(proj.Name, issue.ID, model.IssueStateClosed)
	switch {
	case errors.Is(err, store.ErrNotFound):
		m.setToast(fmt.Sprintf("Dispatch issue %s no longer exists", issue.ID), true)
	case err != nil:
		m.setToast(fmt.Sprintf("Close %s failed: %v", issue.ID, err), true)
	default:
		if m.isIssueSelected(issue) {
			m.toggleCurrentIssueSelection()
		}
		m.setToast("Closed "+closed.ID, false)
		m.setToastCLI(fmt.Sprintf("dispatch issue close %s --project %s", model.IssueSpec(model.SourceDispatch, closed.ID), cliQuote(proj.Name)))
	}
	return m.refreshDispatchIssuesCmd(proj.Name)
}

func (m *Model) refreshDispatchIssuesCmd(project string) tea.Cmd {
	proj, ok := m.selectedProject()
	if !ok || proj.Name != strings.TrimSpace(project) {
		return nil
	}
	prov := m.providerFor(model.SourceDispatch)
	if prov == nil || !prov.Available() {
		return nil
	}
	key := issuesCacheKey(proj.Name, prov.Name())
	m.issuesPending[key] = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		items, err := prov.List(ctx, proj, "open", 50)
		return issuesLoadedMsg{project: proj.Name, source: prov.Name(), items: items, err: err}
	}
}

func (m *Model) hasConnectedIssueSource() bool {
	return len(issues.ConfigurableOnly(m.availableIssueSources())) > 0
}

func (m *Model) emptyIssuesText() string {
	if m.hasConnectedIssueSource() {
		return "No open issues."
	}
	if m.keys.first(ctxMain, actNewAgent) == "" {
		return m.noIssueSourcesNote()
	}
	return "No issues yet. Open Settings to connect GitHub or Linear."
}
