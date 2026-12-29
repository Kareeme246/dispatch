package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (m *Model) handleFocusViewKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	ctx, action := m.resolveKey(msg.String())
	if ctx == ctxDetail {
		return m.runDetailAction(action)
	}
	if action == actPrevTab || action == actNextTab {
		m.closeFocusView()
	}
	return m.runMainAction(action)
}

func (m *Model) scrollFocusView(apply func(scroll int) int) {
	switch {
	case m.runDetail != nil:
		m.runDetail.scroll = maxInt(0, apply(m.runDetail.scroll))
	case m.issueDetail != nil:
		m.issueDetail.scroll = maxInt(0, apply(m.issueDetail.scroll))
	case m.projectInfo != nil:
		m.projectInfo.scroll = maxInt(0, apply(m.projectInfo.scroll))
	}
}

func (m *Model) runDetailAction(action keyAction) (tea.Model, tea.Cmd) {
	switch action {
	case actScrollDown:
		m.scrollFocusView(func(s int) int { return s + 1 })
		return m, nil
	case actScrollUp:
		m.scrollFocusView(func(s int) int { return s - 1 })
		return m, nil
	case actPageDown:
		m.scrollFocusView(func(s int) int { return s + 8 })
		return m, nil
	case actPageUp:
		m.scrollFocusView(func(s int) int { return s - 8 })
		return m, nil
	case actScrollTop:
		m.scrollFocusView(func(int) int { return 0 })
		return m, nil
	case actScrollBottom:
		m.scrollFocusView(func(int) int { return 1 << 20 })
		return m, nil
	case actPalette:
		return m, m.openPalette()
	}

	switch {
	case m.runDetail != nil:
		return m.handleRunDetailAction(action)
	case m.issueDetail != nil:
		issue := m.issueDetail.issue
		switch action {
		case actBack:
			m.issueDetail = nil
		case actDispatch:
			m.issueDetail = nil
			return m, m.openDispatchWizardForIssue(issue)
		case actOpenBrowser:
			if u := m.issueDetail.resolvedURL(); u != "" {
				return m, openExternalURLCmd(u)
			}
			m.setToast("This issue has no external URL", true)
		}
	case m.projectInfo != nil:
		switch action {
		case actBack:
			m.projectInfo = nil
		case actSettings:
			return m, m.openSettings()
		}
	}
	if action == actSettings {
		return m, m.openSettings()
	}
	return m, nil
}

func (m *Model) hasDialog() bool {
	return m.onboardingModal != nil || m.wizard != nil || m.issueEditor != nil || m.addProjModal != nil || m.addHostModal != nil || m.settingsModal != nil || m.closeConfirm != nil || m.releaseConfirm != nil || m.pruneModal != nil || m.messagesOverlay != nil || m.showHelp
}

func (m *Model) hasOpenModal() bool {
	return m.palette != nil || m.hasDialog()
}

func (m *Model) hasFocusView() bool {
	return m.runDetail != nil || m.issueDetail != nil || m.projectInfo != nil
}

func (m *Model) closeFocusView() {
	m.runDetail = nil
	m.issueDetail = nil
	m.projectInfo = nil
}

func (m *Model) jumpToSelectedRunBlock() tea.Cmd {
	runs := m.visibleRuns()
	if m.agentCursor < 0 || m.agentCursor >= len(runs) {
		m.setToast("No agent run selected", true)
		return nil
	}
	run := runs[m.agentCursor]
	if !canFocusRun(run) {
		m.setToast(fmt.Sprintf("Run %s has no live Rex block (%s)", run.ID, run.Status), true)
		return nil
	}
	return m.focusRunCmd(run.ID)
}

func (m *Model) openProjectInfo(proj model.Project) {
	m.closeFocusView()
	m.projectInfo = newProjectInfoView(proj, m.runs)
	m.activePane = paneMain
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	ctx, action := m.resolveKey(msg.String())
	if ctx == ctxInbox {
		return m, m.handleInboxAction(action)
	}
	return m.runMainAction(action)
}

func (m *Model) runMainAction(action keyAction) (tea.Model, tea.Cmd) {
	switch action {
	case actQuit:
		m.quitting = true
		m.close()
		return m, tea.Quit

	case actHelp:
		m.showHelp = true
		return m, nil

	case actBack:
		if m.activePane == paneProjects && !m.inOverview() {
			m.clearProjectSelection()
			return m, nil
		}
		if m.activePane == paneMain {
			if m.isIssuesTab() && m.clearCurrentProjectIssueSelection() {
				return m, nil
			}
			m.activePane = paneProjects
			if proj, ok := m.selectedProject(); ok {
				m.selectProjectByName(proj.Name)
				m.clampProjectCursor()
			}
		}
		return m, nil

	case actFocusList:
		if m.activePane == paneProjects {
			if m.inOverview() {
				m.activePane = paneMain
				m.clampAgentCursor()
				return m, nil
			}
			if m.projectCursor >= 1 && m.projectCursor <= len(m.projects) {
				return m, m.triggerEnter()
			}
			m.activePane = paneMain
			m.clampAgentCursor()
		}
		return m, nil

	case actMoveDown:
		return m, m.moveCursor(m.activePane, 1)

	case actMoveUp:
		return m, m.moveCursor(m.activePane, -1)

	case actTop:
		return m, m.jumpCursor(m.activePane, false)

	case actBottom:
		return m, m.jumpCursor(m.activePane, true)

	case actPrevTab, actNextTab:
		if m.activePane != paneMain {
			if action == actNextTab {
				return m.runMainAction(actFocusList)
			}
			return m, nil
		}
		if action == actPrevTab {
			return m, m.cycleMainTab(-1)
		}
		return m, m.cycleMainTab(1)

	case actSettings:
		return m, m.openSettings()

	case actAddHost:
		return m, m.openAddHost()

	case actAddProject:
		m.addProjModal = newAddProjectModal(m.runner, m.store)
		return m, nil

	case actPalette:
		return m, m.openPalette()

	case actPrune:
		return m, m.openPruneModal()

	case actMessages:
		m.openMessages()
		return m, nil

	case actInbox:
		return m, m.jumpToInbox()

	case actFocusInbox:
		if len(m.inboxRuns()) > 0 {
			return m, m.jumpToInbox()
		}
		m.setToast("No agent needs you right now", false)
		return m, nil

	case actCreateIssue:
		return m, m.openIssueEditor()

	case actExploreIssue:
		if m.activePane == paneMain && m.isIssuesTab() {
			return m, m.openSelectedIssueDetail()
		}
		m.setToast("Select an issue on the issues tab to explore", true)
		return m, nil

	case actOpenBrowser:
		if m.activePane == paneMain && m.isIssuesTab() {
			if m.issueCursor >= 0 && m.issueCursor < len(m.issues) {
				if u := strings.TrimSpace(m.issues[m.issueCursor].URL); u != "" {
					return m, openExternalURLCmd(u)
				}
				m.setToast("This issue has no external URL", true)
				return m, nil
			}
			m.setToast("No issue selected", true)
			return m, nil
		}
		m.setToast("Select an issue on the issues tab to open its link", true)
		return m, nil

	case actSelectIssue:
		if m.activePane == paneMain && m.isIssuesTab() {
			m.toggleCurrentIssueSelection()
			return m, nil
		}
		m.setToast("Select an issue on the Issues tab to toggle selection", true)
		return m, nil

	case actNewAgent:
		return m, m.openNewAgentWizard()

	case actDispatch:
		if m.activePane == paneMain && m.isIssuesTab() {
			return m, m.openDispatchWizardForSelection()
		}
		if m.inOverview() {
			m.setToast("Select a project to browse its issues and dispatch", true)
			return m, nil
		}
		m.setToast("Select an issue on the Issues tab to dispatch", true)
		return m, nil

	case actInfo:
		switch m.activePane {
		case paneProjects:
			if m.projectCursor >= 1 && m.projectCursor <= len(m.projects) {
				m.openProjectInfo(m.projects[m.projectCursor-1])
				return m, nil
			}
			m.setToast("Select a project to inspect", true)
			return m, nil
		case paneMain:
			if m.isRunsTab() {
				runs := m.visibleRuns()
				if len(runs) > 0 && m.agentCursor >= 0 && m.agentCursor < len(runs) {
					m.openRunDetail(runs[m.agentCursor], "")
					return m, nil
				}
				m.setToast("No run selected to inspect", true)
				return m, nil
			}
			return m, m.openSelectedIssueDetail()
		}
		return m, nil

	case actJumpToBlock:
		if m.activePane == paneMain && m.isAgentsTab() {
			return m, m.jumpToSelectedRunBlock()
		}
		m.setToast("Select an agent on the Agents tab to jump to its Rex block", true)
		return m, nil

	case actSuspend:
		return m, m.suspendSelectedRun()

	case actResume:
		return m, m.resumeSelectedRun()

	case actProxy:
		return m, m.proxySelectedRun()

	case actStartReview:
		return m, m.startReviewSelectedRun()

	case actToggleFilter:
		if !m.isAgentsTab() && !m.isHistoryTab() {
			return m, nil
		}
		m.filterAgentsByProject = !m.filterAgentsByProject
		m.agentCursor = 0
		m.agentOffset = 0
		if m.filterAgentsByProject {
			if p, ok := m.selectedProject(); ok {
				m.setToast("Agents filtered to project: "+p.Name, false)
			} else {
				m.setToast("Agents filter: selected project", false)
			}
		} else {
			m.setToast("Agents filter: all projects", false)
		}
		return m, nil

	case actRefresh:
		m.snapshotCurrentIssuesSelection()
		m.setToast("Refreshing issues, hosts, and daemon snapshot...", false)
		m.loadProjectsFromStore()
		detailCmd := m.refreshIssueDetailsCmd()
		cmds := []tea.Cmd{m.fetchSnapshotCmd()}
		if cmd := m.refreshIssuesForCurrentProjectCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if detailCmd != nil {
			cmds = append(cmds, detailCmd)
		}
		return m, tea.Batch(cmds...)

	case actClose:
		return m, m.closeSelection()

	case actOpen:
		return m, m.triggerEnter()
	}

	return m, nil
}

func (m *Model) moveCursor(pane paneID, delta int) tea.Cmd {
	switch pane {
	case paneProjects:
		total := len(m.projects) + 1
		if total <= 0 {
			return nil
		}
		m.projectCursor += delta
		m.clampProjectCursor()
		return nil
	case paneMain:
		if m.isRunsTab() {
			runs := m.visibleRuns()
			if len(runs) == 0 {
				return nil
			}
			m.agentCursor += delta
			m.clampAgentCursor()
			return nil
		}
		if len(m.issues) == 0 {
			return nil
		}
		prev := m.issueCursor
		m.issueCursor += delta
		m.clampIssueCursor()
		if m.issueCursor != prev {
			m.recordSelectedIssueID()
			return m.maybeLoadIssueDetailCmd()
		}
		return nil
	}
	return nil
}

func (m *Model) jumpCursor(pane paneID, bottom bool) tea.Cmd {
	switch pane {
	case paneProjects:
		if bottom {
			m.projectCursor = m.sidebarAddHostIdx()
		} else {
			m.projectCursor = 0
		}
		m.clampProjectCursor()
		return nil
	case paneMain:
		if m.isRunsTab() {
			runs := m.visibleRuns()
			if bottom && len(runs) > 0 {
				m.agentCursor = len(runs) - 1
			} else {
				m.agentCursor = 0
			}
			m.clampAgentCursor()
			return nil
		}
		prev := m.issueCursor
		if bottom && len(m.issues) > 0 {
			m.issueCursor = len(m.issues) - 1
		} else {
			m.issueCursor = 0
		}
		m.clampIssueCursor()
		if m.issueCursor != prev {
			m.recordSelectedIssueID()
			return m.maybeLoadIssueDetailCmd()
		}
		return nil
	}
	return nil
}

func (m *Model) refreshIssuesForCurrentProjectCmd() tea.Cmd {
	if _, ok := m.selectedProject(); !ok {
		return nil
	}
	return m.loadIssuesCmd()
}

func (m *Model) openSelectedIssueDetail() tea.Cmd {
	if m.issueCursor < 0 || m.issueCursor >= len(m.issues) {
		m.setToast("No issue selected", true)
		return nil
	}
	issue := m.issues[m.issueCursor]
	proj, hasProj := m.selectedProject()
	key := issueDetailKey(proj.Name, issue.Source, issue.ID)
	cached := m.issueDetailCache[key]
	state := m.issueDetailState(key)
	unavailable := ""
	if hasProj {
		unavailable = m.issueUnavailableReason(issue.Source)
	}
	shouldFetch := cached == nil && state.err == "" && !state.loading && hasProj && unavailable == ""
	m.closeFocusView()
	m.activePane = paneMain
	m.issueDetail = newIssueDetailView(proj.Name, issue.Source, m.sourceDisplayName(issue.Source), key, issue, cached, false)
	m.issueDetail.unavailableReason = unavailable
	if cached == nil {
		m.issueDetail.errText = state.err
		m.issueDetail.loading = state.loading || shouldFetch
	}
	if !shouldFetch {
		return nil
	}
	return m.issueDetailFetchCmd(proj, issue)
}

func (m *Model) triggerEnter() tea.Cmd {
	switch m.activePane {
	case paneProjects:
		if m.projectCursor == 0 {
			m.addProjModal = newAddProjectModal(m.runner, m.store)
			return nil
		}
		if m.projectCursor == m.sidebarAddHostIdx() {
			return m.openAddHost()
		}
		if m.projectCursor >= 1 && m.projectCursor <= len(m.projects) {
			return m.openProject(m.projects[m.projectCursor-1].Name)
		}
	case paneMain:
		if m.isRunsTab() {
			runs := m.visibleRuns()
			if m.agentCursor >= 0 && m.agentCursor < len(runs) {
				return m.enterRun(runs[m.agentCursor])
			}
			if m.isHistoryTab() {
				m.setToast("No past run selected", true)
			} else {
				m.setToast("No agent run selected", true)
			}
			return nil
		}
		if m.isIssuesTab() {
			return m.openDispatchWizardForSelection()
		}
		return m.openSelectedIssueDetail()
	}
	return nil
}

func (m *Model) enterRun(run model.Run) tea.Cmd {
	return commandByID(m.enterCommand(run)).run(m.forRun(run))
}

func (m *Model) openProject(name string) tea.Cmd {
	m.snapshotCurrentIssuesSelection()
	m.selectedProjectName = name
	m.activePane = paneMain
	m.clampAgentCursor()
	return m.refreshIssuesForCurrentProjectCmd()
}

func (m *Model) resumeSelectedRun() tea.Cmd {
	runs := m.visibleRuns()
	if len(runs) == 0 || m.agentCursor < 0 || m.agentCursor >= len(runs) {
		m.setToast("No agent run selected", true)
		return nil
	}
	return m.resumeRun(runs[m.agentCursor])
}

func resumeUnavailableMessage(run model.Run) string {
	if run.Status.IsActive() || run.Status == model.RunQueued {
		return fmt.Sprintf("Run %s is %s - cannot resume active run", run.ID, run.Status)
	}
	return fmt.Sprintf("Run %s has no preserved %s to resume", run.ID, run.WorkspaceKind())
}

func (m *Model) resumeRun(run model.Run) tea.Cmd {
	if run.Status.IsActive() || run.Status == model.RunQueued {
		m.setToast(resumeUnavailableMessage(run), true)
		return nil
	}
	if !run.HasWorkspace() {
		m.setToast(resumeUnavailableMessage(run), true)
		return nil
	}
	if m.daemon == nil {
		m.setToast("Daemon client unavailable", true)
		return nil
	}
	api := m.daemon
	runID := run.ID
	ctx, seq := m.beginRunRequest(runID, "resuming...", requestTimeoutRunAction)
	return func() tea.Msg {
		updated, err := api.ResumeRun(ctx, runID)
		return runActionMsg{action: "Resumed", runID: runID, seq: seq, run: updated, err: err}
	}
}
