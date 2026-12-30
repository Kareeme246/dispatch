package tui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (m *Model) fetchSnapshotCmd() tea.Cmd {
	if m.daemon == nil {
		return nil
	}
	api := m.daemon
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		snap, err := api.Snapshot(ctx)
		return snapshotLoadedMsg{snapshot: snap, err: err}
	}
}

func (m *Model) snapshotCurrentIssuesSelection() {
	m.recordSelectedIssueID()
}

func (m *Model) recordSelectedIssueID() {
	if m.issuesProject == "" || m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		return
	}
	m.selectedIssueByKey[m.issuesProject] = issueUID(m.issues[m.issueCursor])
}

func (m *Model) issuesLoading() bool {
	proj, ok := m.selectedProject()
	if !ok {
		return false
	}
	for _, p := range m.availableIssueSources() {
		if m.issuesPending[issuesCacheKey(proj.Name, p.Name())] {
			return true
		}
	}
	return false
}

func (m *Model) rebuildIssueList() {
	proj, ok := m.selectedProject()
	if !ok {
		m.issues = nil
		m.issuesProject = ""
		m.issueCursor = 0
		m.issueOffset = 0
		return
	}
	uid := m.selectedIssueByKey[proj.Name]
	if m.issuesProject == proj.Name && m.issueCursor >= 0 && m.issueCursor < len(m.issues) {
		uid = issueUID(m.issues[m.issueCursor])
	}
	merged := make([]model.Issue, 0, 32)
	for _, p := range m.availableIssueSources() {
		merged = append(merged, m.issuesCache[issuesCacheKey(proj.Name, p.Name())]...)
	}
	m.issues = merged
	m.issuesProject = proj.Name
	m.restoreIssueCursorByID(uid)
	m.syncIssueDetailFromList()
}

func (m *Model) restoreIssueCursorByID(uid string) {
	if uid != "" {
		for i, it := range m.issues {
			if issueUID(it) == uid {
				m.issueCursor = i
				m.clampIssueCursor()
				return
			}
		}
	}
	m.clampIssueCursor()
}

func (m *Model) loadIssuesCmd() tea.Cmd {
	proj, ok := m.selectedProject()
	if !ok {
		m.rebuildIssueList()
		return nil
	}
	if m.issuesProject != proj.Name {
		m.recordSelectedIssueID()
		m.issueCursor = 0
		m.issueOffset = 0
	}
	m.rebuildIssueList()
	cmds := make([]tea.Cmd, 0, len(m.issueProviders)+1)
	for _, p := range m.availableIssueSources() {
		key := issuesCacheKey(proj.Name, p.Name())
		if m.issuesPending[key] {
			continue
		}
		m.issuesPending[key] = true
		cmds = append(cmds, m.fetchIssuesAsyncCmd(proj, p))
	}
	if detailCmd := m.maybeLoadIssueDetailCmd(); detailCmd != nil {
		cmds = append(cmds, detailCmd)
	}
	return tea.Batch(cmds...)
}

func (m *Model) fetchIssuesAsyncCmd(proj model.Project, prov issues.Provider) tea.Cmd {
	srcName := prov.Name()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		items, err := prov.List(ctx, proj, "open", 50)
		return issuesLoadedMsg{
			project: proj.Name,
			source:  srcName,
			items:   items,
			err:     err,
		}
	}
}

func (m *Model) maybeLoadIssueDetailCmd() tea.Cmd {
	proj, ok := m.selectedProject()
	if !ok || m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		return nil
	}
	issue := m.issues[m.issueCursor]
	prov := m.providerFor(issue.Source)
	if prov == nil || !prov.Available() {
		return nil
	}
	key := issueDetailKey(proj.Name, issue.Source, issue.ID)
	if _, exists := m.issueDetailCache[key]; exists {
		return nil
	}
	state := m.issueDetailState(key)
	if state.loading || state.err != "" || state.unavailable {
		return nil
	}
	return m.issueDetailFetchCmd(proj, issue)
}

func (m *Model) findRunByID(runID string) (model.Run, bool) {
	for _, r := range m.runs {
		if r.ID == runID {
			return r, true
		}
	}
	return model.Run{}, false
}

func (m *Model) applySnapshot(snap *ipc.StateSnapshot) {
	if snap == nil {
		return
	}
	m.daemonTried = true
	m.daemonOnline = true
	m.daemonStatus = snap.Daemon
	m.resourceErr = snap.ResourceErr
	m.hosts = snap.Hosts
	m.runs = snap.Runs
	m.syncRunDetail()
	m.clampAgentsAndIssues()
}

func (m *Model) upsertRun(run model.Run) {
	if run.ID == "" {
		return
	}
	m.noteRunTransition(run)
	for i := range m.runs {
		if m.runs[i].ID == run.ID {
			m.runs[i] = run
			m.syncRunDetailRun(run)
			return
		}
	}
	m.runs = append([]model.Run{run}, m.runs...)
	m.syncRunDetailRun(run)
	m.clampAgentCursor()
}

func (m *Model) selectedProject() (model.Project, bool) {
	for _, p := range m.projects {
		if p.Name == m.selectedProjectName {
			return p, true
		}
	}
	return model.Project{}, false
}

func (m *Model) inOverview() bool {
	_, ok := m.selectedProject()
	return !ok
}

func (m *Model) clearProjectSelection() {
	m.snapshotCurrentIssuesSelection()
	m.selectedProjectName = ""
	m.issues = nil
	m.agentCursor = 0
	m.agentOffset = 0
	m.clampAgentCursor()
}

func (m *Model) selectProjectByName(name string) {
	m.selectedProjectName = name
	for i, p := range m.projects {
		if p.Name == name {
			m.projectCursor = i + 2
			break
		}
	}
	m.clampProjectCursor()
}

func (m *Model) clampAllOffsets() {
	m.clampProjectCursor()
	m.clampAgentCursor()
	m.clampIssueCursor()
}

func (m *Model) sidebarProjectAt(cursor int) (model.Project, bool) {
	idx := cursor - 2
	if idx < 0 || idx >= len(m.projects) {
		return model.Project{}, false
	}
	return m.projects[idx], true
}

func (m *Model) sidebarAddHostIdx() int {
	return len(m.projects) + 2
}

func (m *Model) clampProjectCursor() {
	if m.projectCursor < 0 {
		m.projectCursor = 0
	}
	if m.projectCursor > m.sidebarAddHostIdx() {
		m.projectCursor = m.sidebarAddHostIdx()
	}
	rows := m.computeLayout().projectsListRows
	listCursor := minInt(m.projectCursor, len(m.projects)+1)
	m.projectOffset = adjustOffset(listCursor, m.projectOffset, rows, len(m.projects)+2)
}

func (m *Model) clampIssueCursor() {
	total := len(m.issues)
	if total == 0 {
		m.issueCursor = 0
		m.issueOffset = 0
		return
	}
	if m.issueCursor < 0 {
		m.issueCursor = 0
	}
	if m.issueCursor >= total {
		m.issueCursor = total - 1
	}
	rows := m.issuesViewportRows(m.computeLayout())
	m.issueOffset = adjustOffset(m.issueCursor, m.issueOffset, rows, total)
}

func adjustOffset(cursor, offset, visible, total int) int {
	if visible <= 0 || total <= visible {
		return 0
	}
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+visible {
		offset = cursor - visible + 1
	}
	maxOff := total - visible
	if offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}
	return offset
}
