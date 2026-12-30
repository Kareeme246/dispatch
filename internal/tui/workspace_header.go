package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

const minCrumbWidth = 4

func fitWorkspaceHeader(st styles, width int, offline string, includeVersion bool, version string, updateAvail bool, buildLeft func(leftBudget int) string) string {
	if width <= 0 {
		return ""
	}
	clamp := lipgloss.NewStyle().MaxWidth(width).MaxHeight(1)
	right := strings.TrimSpace(offline)
	rightW := lipgloss.Width(right)
	leftBudget := width
	if rightW > 0 {
		leftBudget = maxInt(0, width-rightW-1)
	}
	left := buildLeft(leftBudget)
	if includeVersion {
		badge := renderVersionBadge(st, version, updateAvail)
		if badge != "" {
			badgeW := lipgloss.Width(badge)
			leftW := lipgloss.Width(left)
			need := leftW + badgeW + 2
			if rightW > 0 {
				need += rightW + 1
			}
			if need <= width {
				if right != "" {
					right = badge + " " + right
				} else {
					right = badge
				}
				rightW = lipgloss.Width(right)
			}
		}
	}
	if right == "" {
		return clamp.Render(left)
	}
	left = lipgloss.NewStyle().MaxWidth(leftBudget).MaxHeight(1).Render(left)
	leftW := lipgloss.Width(left)
	if leftW <= 0 {
		return clamp.Render(right)
	}
	gap := maxInt(1, width-leftW-rightW)
	return clamp.Render(left + strings.Repeat(" ", gap) + right)
}

func (m *Model) mainHintRow(width int) string {
	if m.activePane != paneMain || width <= 0 {
		return ""
	}
	var hints []string
	if m.computeLayout().stacked && !m.traceOpen() {
		scope := "overview"
		if proj, ok := m.selectedProject(); ok {
			scope = proj.Name
		}
		hints = append(hints, truncateText(scope, maxInt(minCrumbWidth, width/3)))
	}
	if m.hasFocusView() {
		hints = append(hints, m.hintFor(cmdBack, m.app()))
	}
	if tabsKey := m.livePair(actPrevTab, actNextTab); tabsKey != "" {
		hints = append(hints, keyHint(tabsKey, "tabs"))
	}
	if m.traceOpen() {
		hints = append(hints, m.hintFor(cmdTraceList, m.app()))
	} else if m.isHistoryTab() {
		hints = append(hints, m.hintFor(cmdTrace, m.app()))
	}
	return m.styles.rowMuted.MaxWidth(width).MaxHeight(1).Render(truncateText(joinHints(hints...), width))
}

func (m *Model) runsHeader(leftBudget int) string {
	return m.renderTabs(m.activePane == paneMain, leftBudget)
}

func (m *Model) headerBudget() int {
	width := m.computeLayout().mainInnerW
	if offline := lipgloss.Width(strings.TrimSpace(m.daemonStatusTag(width))); offline > 0 {
		return maxInt(0, width-offline-1)
	}
	return width
}

func (m *Model) appendCrumb(tabs string, leftBudget int) string {
	st := m.styles
	crumb := " " + st.syncTag.Render("›") + " "
	name := m.focusViewCrumb()
	room := leftBudget - lipgloss.Width(tabs) - lipgloss.Width(crumb)
	if room >= minCrumbWidth {
		return tabs + crumb + st.paneTitleAct.Render(truncateText(name, room))
	}
	room = maxInt(1, leftBudget-lipgloss.Width(crumb))
	return crumb + st.paneTitleAct.Render(truncateText(name, room))
}

func (m *Model) renderMainHeader(lay layoutMetrics, focused bool) string {
	offline := m.daemonStatusTag(lay.mainInnerW)
	return fitWorkspaceHeader(m.styles, lay.mainInnerW, offline, true, m.version, m.updateAvailable(), func(leftBudget int) string {
		if m.hasFocusView() {
			return m.appendCrumb(m.renderTabs(focused, 0), leftBudget)
		}
		if m.isIssuesTab() {
			header, _ := m.issuesHeader(leftBudget)
			return header
		}
		return m.runsHeader(leftBudget)
	})
}
