package tui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (m *Model) currentProjectKey() string {
	proj, ok := m.selectedProject()
	if !ok {
		return ""
	}
	return proj.Name
}

func (m *Model) toggleCurrentIssueSelection() {
	projName := m.currentProjectKey()
	if projName == "" || m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		return
	}
	if m.selectedIssuesByProj == nil {
		m.selectedIssuesByProj = make(map[string][]string)
	}
	uid := issueUID(m.issues[m.issueCursor])
	cur := m.selectedIssuesByProj[projName]
	for i, existing := range cur {
		if existing == uid {
			cur = append(cur[:i], cur[i+1:]...)
			if len(cur) == 0 {
				delete(m.selectedIssuesByProj, projName)
			} else {
				m.selectedIssuesByProj[projName] = cur
			}
			return
		}
	}
	m.selectedIssuesByProj[projName] = append(cur, uid)
}

func (m *Model) isIssueSelected(issue model.Issue) bool {
	projName := m.currentProjectKey()
	if projName == "" {
		return false
	}
	uid := issueUID(issue)
	for _, existing := range m.selectedIssuesByProj[projName] {
		if existing == uid {
			return true
		}
	}
	return false
}

func (m *Model) selectedIssuesForCurrentProject() []model.Issue {
	projName := m.currentProjectKey()
	if projName == "" {
		return nil
	}
	uids := m.selectedIssuesByProj[projName]
	if len(uids) == 0 || len(m.issues) == 0 {
		return nil
	}
	byUID := make(map[string]model.Issue, len(m.issues))
	for _, it := range m.issues {
		byUID[issueUID(it)] = it
	}
	out := make([]model.Issue, 0, len(uids))
	for _, uid := range uids {
		if it, ok := byUID[uid]; ok {
			out = append(out, it)
		}
	}
	return out
}

func (m *Model) selectedIssueCount() int {
	return len(m.selectedIssuesForCurrentProject())
}

func (m *Model) clearCurrentProjectIssueSelection() bool {
	projName := m.currentProjectKey()
	if projName == "" {
		return false
	}
	if len(m.selectedIssuesByProj[projName]) == 0 {
		return false
	}
	delete(m.selectedIssuesByProj, projName)
	return true
}

func (m *Model) clearProjectIssueSelection(projectName string) {
	if projectName == "" || m.selectedIssuesByProj == nil {
		return
	}
	delete(m.selectedIssuesByProj, projectName)
}

func (m *Model) dispatchTargetIssues() []model.Issue {
	if selected := m.selectedIssuesForCurrentProject(); len(selected) > 0 {
		return selected
	}
	if m.issueCursor >= 0 && m.issueCursor < len(m.issues) {
		return []model.Issue{m.issues[m.issueCursor]}
	}
	return nil
}

func (m *Model) openDispatchWizardForSelection() tea.Cmd {
	targets := m.dispatchTargetIssues()
	if len(targets) == 0 {
		m.setToast("No issue selected to dispatch", true)
		return nil
	}
	return m.openDispatchWizardForIssues(targets)
}

func (m *Model) openDispatchWizardForIssues(selected []model.Issue) tea.Cmd {
	if len(selected) == 0 {
		return nil
	}
	proj, ok := m.selectedProject()
	if !ok {
		m.setToast("Select or add a project first", true)
		return nil
	}
	if m.harnessReg != nil {
		m.harnesses = m.harnessReg.DetectLocal(context.Background())
	}
	m.closeFocusView()
	m.activePane = paneMain
	m.wizard = newMultiDispatchWizard(m.cfg, proj, selected, m.harnesses, m.hosts, m.harnessReg)

	cmds := make([]tea.Cmd, 0, len(selected))
	for _, issue := range selected {
		key := issueDetailKey(proj.Name, issue.Source, issue.ID)
		if cached := m.issueDetailCache[key]; cached != nil {
			m.wizard.setIssueDetail(key, cached)
			continue
		}
		prov := m.providerFor(issue.Source)
		if prov == nil || !prov.Available() {
			m.wizard.setIssueDetailUnavailable(key, m.issueUnavailableReason(issue.Source))
			continue
		}
		state := m.issueDetailState(key)
		if state.unavailable {
			m.wizard.setIssueDetailUnavailable(key, state.err)
			continue
		}
		if state.err != "" {
			m.wizard.setIssueDetailError(key, state.err)
			continue
		}
		if state.loading {
			m.wizard.setIssueDetailLoading(key)
			continue
		}
		m.wizard.setIssueDetailLoading(key)
		if cmd := m.issueDetailFetchCmd(proj, issue); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	return tea.Batch(cmds...)
}

func (m *Model) issuesSelectionHeaderBadge() string {
	n := m.selectedIssueCount()
	if n == 0 {
		return ""
	}
	return m.styles.selectionPill.Render(fmt.Sprintf("%d selected", n))
}

func (m *Model) issuesFooterHints() string {
	if n := m.selectedIssueCount(); n > 0 {
		return joinHints(
			fmt.Sprintf("%d selected", n),
			m.keys.hint(ctxMain, actSelectIssue, "toggle"),
			m.keys.hint(ctxMain, actDispatch, "dispatch"),
			m.keys.hint(ctxMain, actBack, "clear"),
			m.keys.pairHint(ctxMain, actPrevTab, actNextTab, "tabs"),
			m.keys.hint(ctxMain, actHelp, "keys"),
			m.keys.hint(ctxMain, actQuit, "quit"),
		)
	}
	return joinHints(
		m.keys.hint(ctxMain, actOpen, "dispatch"),
		m.keys.hint(ctxMain, actSelectIssue, "select"),
		m.keys.hint(ctxMain, actCreateIssue, "new issue"),
		m.keys.hint(ctxMain, actNewAgent, "new agent"),
		m.selectedDispatchIssueHint(),
		m.keys.hint(ctxMain, actExploreIssue, "explore"),
		m.selectedIssueLinkHint(),
		m.keys.pairHint(ctxMain, actPrevTab, actNextTab, "tabs"),
		m.keys.hint(ctxMain, actBack, "projects"),
		m.keys.hint(ctxMain, actHelp, "keys"),
		m.keys.hint(ctxMain, actSettings, "settings"),
		m.keys.hint(ctxMain, actQuit, "quit"),
	)
}

func formatRunIssueBadge(run model.Run) string {
	all := run.AllIssues()
	if len(all) == 0 {
		return formatIssueBadge(run.Source, run.IssueID)
	}
	primary := formatIssueBadge(all[0].Source, all[0].ID)
	if len(all) == 1 {
		return primary
	}
	return fmt.Sprintf("%s +%d", primary, len(all)-1)
}

func formatWizardHeader(w *dispatchWizard) string {
	if len(w.issues) > 1 {
		primary := formatIssueBadge(w.issues[0].Source, w.issues[0].ID)
		header := fmt.Sprintf("dispatch · %d issues (%s +%d)", len(w.issues), primary, len(w.issues)-1)
		if w.req.Project != "" {
			header += " · " + w.req.Project
		}
		return header
	}
	badge := formatIssueBadge(w.issue.Source, w.issue.ID)
	if w.newIssue {
		badge = "new issue"
	}
	header := fmt.Sprintf("dispatch · %s", badge)
	if w.req.Project != "" {
		header += " · " + w.req.Project
	}
	return header
}

func formatDispatchCLIIssues(req model.DispatchRequest) []string {
	if req.NewIssue != nil {
		return formatNewIssueCLI(*req.NewIssue)
	}
	if len(req.Issues) <= 1 {
		var parts []string
		if req.Source != "" {
			parts = append(parts, "--source", cliQuote(req.Source))
		}
		if req.IssueID != "" {
			parts = append(parts, "--issue", cliQuote(req.IssueID))
		}
		return parts
	}

	sharedSrc := model.NormalizeIssueSource(req.Issues[0].Source)
	sameSource := sharedSrc != ""
	for _, it := range req.Issues[1:] {
		if model.NormalizeIssueSource(it.Source) != sharedSrc {
			sameSource = false
			break
		}
	}

	parts := make([]string, 0, len(req.Issues)*2+2)
	if sameSource {
		parts = append(parts, "--source", cliQuote(sharedSrc))
		for _, it := range req.Issues {
			parts = append(parts, "--issue", cliQuote(model.NormalizeIssueID(it.ID)))
		}
		return parts
	}
	for _, it := range req.Issues {
		src := model.NormalizeIssueSource(it.Source)
		id := model.NormalizeIssueID(it.ID)
		val := id
		if src != "" {
			val = src + ":" + id
		}
		parts = append(parts, "--issue", cliQuote(val))
	}
	return parts
}
