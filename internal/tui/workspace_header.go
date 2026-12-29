package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/tools"
)

const minCrumbWidth = 4

func fitWorkspaceHeader(st styles, width int, offline string, includeVersion bool, version string, buildLeft func(leftBudget int) string) string {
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
		label := displayVersion(tools.ShortVersion(version))
		if label != "" {
			badge := st.syncTag.Render(label)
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

func (m *Model) runsHeader(leftBudget int) (header string, filterShown bool) {
	header = m.renderTabs(m.activePane == paneMain)
	if withCap := m.withTabsCap(header); lipgloss.Width(withCap) <= leftBudget {
		header = withCap
	}
	filter := m.capForCommand(cmdFilter, m.app(), m.styles.rowMuted)
	if candidate := joinCaps(header, filter); lipgloss.Width(candidate) <= leftBudget {
		return candidate, true
	}
	return header, false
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
	back := capGap + m.capForCommand(cmdBack, m.app(), st.detailValue)
	name := m.focusViewCrumb()
	need := lipgloss.Width(crumb) + lipgloss.Width(name) + lipgloss.Width(back)
	if withCap := m.withTabsCap(tabs); lipgloss.Width(withCap)+need <= leftBudget {
		tabs = withCap
	}
	room := leftBudget - lipgloss.Width(tabs) - lipgloss.Width(crumb)
	if room-lipgloss.Width(back) >= minCrumbWidth {
		return tabs + crumb + st.paneTitleAct.Render(truncateText(name, room-lipgloss.Width(back))) + back
	}
	room = maxInt(1, leftBudget-lipgloss.Width(crumb)-lipgloss.Width(back))
	return crumb + st.paneTitleAct.Render(truncateText(name, room)) + back
}

func (m *Model) renderMainHeader(lay layoutMetrics, focused bool) string {
	offline := m.daemonStatusTag(lay.mainInnerW)
	return fitWorkspaceHeader(m.styles, lay.mainInnerW, offline, true, m.version, func(leftBudget int) string {
		if m.hasFocusView() {
			return m.appendCrumb(m.renderTabs(focused), leftBudget)
		}
		if m.isIssuesTab() {
			header, _ := m.issuesHeader(leftBudget)
			return header
		}
		header, _ := m.runsHeader(leftBudget)
		return header
	})
}
