package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (m *Model) computeLayout() layoutMetrics {
	w := m.width
	h := m.height

	usableW := m.width - 1
	leftOuterW := usableW * 24 / 100
	if leftOuterW < 22 {
		leftOuterW = 22
	}
	if leftOuterW > 34 {
		leftOuterW = 34
	}
	if usableW-leftOuterW < 30 {
		leftOuterW = maxInt(16, usableW-30)
	}
	mainOuterW := usableW - leftOuterW
	stacked := w < stackedBelowWidth
	if stacked {
		leftOuterW, mainOuterW = w, w
	}

	headRows := 3
	if h < shortBelowHeight {
		headRows = 2
	}
	bodyH := maxInt(1, h-1)
	paneOuterH := bodyH
	paneInnerH := bodyH

	hostSectionRows := m.sidebarHostSectionRows(paneInnerH)
	projectsListRows := maxInt(1, paneInnerH-headRows-hostSectionRows)
	agentsListRows := maxInt(2, paneInnerH-headRows)

	previewRows := maxInt(5, paneInnerH/3)
	if h < shortBelowHeight {
		previewRows = 0
	}
	issuesListRows := maxInt(2, paneInnerH-headRows-previewRows)

	return layoutMetrics{
		width:            w,
		height:           h,
		stacked:          stacked,
		headRows:         headRows,
		paneOuterH:       paneOuterH,
		paneInnerH:       paneInnerH,
		leftOuterW:       leftOuterW,
		leftInnerW:       maxInt(1, leftOuterW-2),
		mainOuterW:       mainOuterW,
		mainInnerW:       maxInt(1, mainOuterW-2),
		projectsListRows: projectsListRows,
		agentsListRows:   agentsListRows,
		hostSectionRows:  hostSectionRows,
		issuesListRows:   issuesListRows,
	}
}

const issuesTabLabel = "issues"

const sidebarHostRowsPerHost = 2

func (m *Model) sidebarHostSectionRows(paneInnerH int) int {
	if m.height < shortBelowHeight {
		return 1
	}
	hostRows := maxInt(1, len(m.hosts)*sidebarHostRowsPerHost)
	maxHostRows := maxInt(sidebarHostRowsPerHost, (paneInnerH-5)/2)
	if hostRows > maxHostRows {
		hostRows = maxHostRows - maxHostRows%sidebarHostRowsPerHost
	}
	return hostRows + 3
}

func (m *Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m *Model) render() string {
	if m.width < minTerminalWidth || m.height < minTerminalHeight {
		return renderTerminalTooSmall(m.width, m.height)
	}

	lay := m.computeLayout()

	if modal, ok := m.renderActiveModal(lay); ok {
		return modal
	}

	var body string
	switch {
	case m.traceOpen():
		body = m.renderTrace(lay)
	case lay.stacked && m.showsSidebar():
		body = m.renderProjectsPane(lay)
	case lay.stacked:
		body = m.renderMainPane(lay)
	default:
		body = lipgloss.JoinHorizontal(lipgloss.Top, m.renderProjectsPane(lay), m.renderColumnSeparator(lay.paneOuterH), m.renderMainPane(lay))
	}
	footer := m.renderFooter(lay.width)

	screen := lipgloss.JoinVertical(lipgloss.Left, body, footer)
	if m.palette != nil {
		return m.renderPaletteOver(screen, lay)
	}
	return screen
}

func (m *Model) showsSidebar() bool {
	return m.activePane == paneProjects && m.wizard == nil && !m.hasFocusView()
}

func (m *Model) renderColumnSeparator(height int) string {
	lines := make([]string, height)
	bar := m.styles.dividerMuted.Render("│")
	for i := 0; i < height; i++ {
		lines[i] = bar
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderProjectsPane(lay layoutMetrics) string {
	focused := m.activePane == paneProjects
	titleStyle := m.styles.paneTitleInact
	divStyle := m.styles.dividerMuted
	if focused {
		titleStyle = m.styles.paneTitleAct
		divStyle = m.styles.dividerActive
	}

	activeCounts := make(map[string]int)
	for _, r := range m.runs {
		if r.Status.IsActive() || r.Status == model.RunQueued {
			activeCounts[r.Project]++
		}
	}
	attentionCounts := m.projectAttentionCounts(time.Now())

	lines := make([]string, 0, lay.paneInnerH)
	if lay.headRows > 2 {
		lines = append(lines, "")
	}
	lines = append(lines, titleStyle.MaxWidth(lay.leftInnerW).MaxHeight(1).Render(truncateText("projects", lay.leftInnerW)))
	lines = append(lines, divStyle.Render(strings.Repeat("─", lay.leftInnerW)))

	total := len(m.projects) + 2
	end := minInt(total, m.projectOffset+lay.projectsListRows)
	for i := m.projectOffset; i < end; i++ {
		if i == 0 {
			lines = append(lines, m.renderAddRow(cmdAddProject, lay.leftInnerW, focused && i == m.projectCursor))
			continue
		}
		if i == 1 {
			marker := "  "
			if m.inOverview() {
				marker = "• "
			}
			label := "(overview)"
			totalActive := 0
			for _, c := range activeCounts {
				totalActive += c
			}
			if totalActive > 0 {
				label = fmt.Sprintf("%s (%d)", label, totalActive)
			}
			text := truncateText(marker+label, lay.leftInnerW)
			if focused && i == m.projectCursor {
				lines = append(lines, m.styles.rowSelected.Width(lay.leftInnerW).MaxWidth(lay.leftInnerW).MaxHeight(1).Render(text))
			} else {
				lines = append(lines, m.styles.rowNormal.MaxWidth(lay.leftInnerW).MaxHeight(1).Render(text))
			}
			continue
		}
		p := m.projects[i-2]
		marker := "  "
		if p.Name == m.selectedProjectName {
			marker = "• "
		}
		label := p.Name
		if attentionCounts[p.Name] > 0 {
			label += " ●"
		}
		if c := activeCounts[p.Name]; c > 0 {
			label = fmt.Sprintf("%s (%d)", label, c)
		}
		text := truncateText(marker+label, lay.leftInnerW)
		if focused && i == m.projectCursor {
			lines = append(lines, m.styles.rowSelected.Width(lay.leftInnerW).MaxWidth(lay.leftInnerW).MaxHeight(1).Render(text))
		} else {
			lines = append(lines, m.styles.rowNormal.MaxWidth(lay.leftInnerW).MaxHeight(1).Render(text))
		}
	}

	hostSection := m.renderSidebarHosts(lay.leftInnerW, lay.hostSectionRows)
	for len(lines) < lay.paneInnerH-len(hostSection) {
		lines = append(lines, "")
	}
	lines = append(lines[:lay.paneInnerH-len(hostSection)], hostSection...)
	content := strings.Join(lines[:lay.paneInnerH], "\n")
	return lipgloss.NewStyle().Padding(0, paneGutter).Width(lay.leftOuterW).MaxWidth(lay.leftOuterW).Height(lay.paneOuterH).MaxHeight(lay.paneOuterH).Render(content)
}

func (m *Model) renderMainPane(lay layoutMetrics) string {
	if m.wizard != nil {
		lines := m.wizard.renderMainWorkspace(m.styles, lay.mainInnerW, lay.paneInnerH, m.spinner.View())
		for len(lines) < lay.paneInnerH {
			lines = append(lines, "")
		}
		content := strings.Join(lines[:lay.paneInnerH], "\n")
		return lipgloss.NewStyle().Padding(0, paneGutter).Width(lay.mainOuterW).MaxWidth(lay.mainOuterW).Height(lay.paneOuterH).MaxHeight(lay.paneOuterH).Render(content)
	}

	focused := m.activePane == paneMain
	divStyle := m.styles.dividerMuted
	if focused {
		divStyle = m.styles.dividerActive
	}
	if !m.hasFocusView() && (m.inOverview() || m.isAgentsTab()) {
		return m.renderRunsPane(lay, focused, divStyle)
	}

	sources := m.availableIssueSources()

	header := m.renderMainHeader(lay, focused)

	lines := make([]string, 0, lay.paneInnerH)
	if lay.headRows > 2 {
		lines = append(lines, m.mainHintRow(lay.mainInnerW))
	}
	lines = append(lines, header)
	lines = append(lines, divStyle.Render(strings.Repeat("─", lay.mainInnerW)))
	lines = append(lines, m.resourceErrLines(lay.mainInnerW)...)
	bodyRows := maxInt(1, lay.paneInnerH-len(lines))

	if view := m.renderFocusView(lay.mainInnerW, lay.paneInnerH-len(lines)); view != nil {
		lines = append(lines, view...)
	} else if m.isRunsTab() {
		if m.isHistoryTab() {
			lines = append(lines, m.renderHistoryList(lay.mainInnerW, bodyRows, focused)...)
		} else {
			runs := m.visibleRuns()
			if len(runs) == 0 {
				lines = append(lines, m.renderEmptyRunsState(lay.mainInnerW, lay.paneInnerH-len(lines))...)
			} else {
				end := minInt(len(runs), m.agentOffset+bodyRows)
				cols := m.runColumns(runs, groupDone, time.Now())
				for i := m.agentOffset; i < end; i++ {
					isCursor := i == m.agentCursor
					lines = append(lines, m.renderAgentRow(runs[i], cols, lay.mainInnerW, focused && isCursor, !focused && isCursor))
				}
			}
		}
	} else {
		hasRow := len(sources) > 0 && len(m.issues) > 0 && m.issueCursor >= 0 && m.issueCursor < len(m.issues)
		if !hasRow {
			lines = append(lines, wrapEmptyStateLines(m.issueStateEntries(), lay.mainInnerW, lay.paneInnerH-len(lines))...)
		} else {
			headerCount := len(lines)
			listRows := m.issuesViewportRows(lay)
			end := minInt(len(m.issues), m.issueOffset+listRows)
			for i := m.issueOffset; i < end; i++ {
				isCursor := i == m.issueCursor
				lines = append(lines, m.renderIssueRow(m.issues[i], lay.mainInnerW, focused && isCursor, !focused && isCursor))
			}
			if end == len(m.issues) {
				lines = append(lines[:headerCount], m.withAddRow(lines[headerCount:], cmdNewIssue, lay.mainInnerW, listRows)...)
			}
			for len(lines) < headerCount+listRows {
				lines = append(lines, "")
			}
			previewLines := m.renderIssuePreview(lay.mainInnerW, lay.paneInnerH-len(lines)-1)
			if len(previewLines) > 0 {
				lines = append(lines, m.styles.dividerMuted.Render(strings.Repeat("─", lay.mainInnerW)))
				lines = append(lines, previewLines...)
			}
		}
	}

	for len(lines) < lay.paneInnerH {
		lines = append(lines, "")
	}
	content := strings.Join(lines[:lay.paneInnerH], "\n")
	return lipgloss.NewStyle().Padding(0, paneGutter).Width(lay.mainOuterW).MaxWidth(lay.mainOuterW).Height(lay.paneOuterH).MaxHeight(lay.paneOuterH).Render(content)
}

func (m *Model) focusViewCrumb() string {
	switch {
	case m.runDetail != nil && m.trace != nil:
		return "Trace › Run " + formatRunIssueBadge(m.runDetail.run)
	case m.runDetail != nil:
		return "Run " + formatRunIssueBadge(m.runDetail.run)
	case m.issueDetail != nil:
		return "Issue " + formatIssueBadge(m.issueDetail.issue.Source, m.issueDetail.issue.ID)
	case m.projectInfo != nil:
		return "Project " + m.projectInfo.project.Name
	case m.trace != nil:
		return "Trace"
	}
	return ""
}

func (m *Model) renderFocusView(width, height int) []string {
	switch {
	case m.runDetail != nil:
		return m.runDetail.render(m.styles, m.keys, width, height, m.spinner.View())
	case m.issueDetail != nil:
		return m.issueDetail.render(m.styles, m.keys, width, height, m.spinner.View())
	case m.projectInfo != nil:
		m.projectInfo.updateCounts(m.runs)
		return m.projectInfo.render(m.styles, m.keys, width, height)
	}
	return nil
}
