package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/tools"
)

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

func (m *Model) appendFilterHeaderTags(left string, leftBudget int) string {
	if m.inOverview() {
		return left
	}
	if !m.filterAgentsByProject {
		candidate := left + " " + m.styles.syncTag.Render("· all projects")
		if lipgloss.Width(candidate) <= leftBudget {
			left = candidate
		}
	}
	if hint := strings.TrimSpace(m.keys.hint(ctxMain, actToggleFilter, "filter")); hint != "" {
		candidate := left + " " + m.styles.syncTag.Render("· "+hint)
		if lipgloss.Width(candidate) <= leftBudget {
			left = candidate
		}
	}
	return left
}

func (m *Model) renderMainHeader(lay layoutMetrics, focused bool, sources int) string {
	offline := m.daemonStatusTag(lay.mainInnerW)
	return fitWorkspaceHeader(m.styles, lay.mainInnerW, offline, true, m.version, func(leftBudget int) string {
		base := m.renderTabs(focused)
		if !m.hasFocusView() {
			if m.isRunsTab() {
				base = m.appendFilterHeaderTags(base, leftBudget)
			}
			if m.isIssuesTab() {
				switch {
				case sources > 0 && m.issuesLoading() && len(m.issues) > 0:
					base += " " + m.styles.syncTag.Render("· syncing")
				case m.issueSourceWarning() != "":
					base += " " + m.styles.errorLine.Render("· "+m.issueSourceWarning())
				}
				if badge := m.issuesSelectionHeaderBadge(); badge != "" {
					base += " " + badge
				}
			}
		}
		if crumb := m.focusViewCrumb(); crumb != "" {
			room := leftBudget - lipgloss.Width(base) - 3
			if room >= 4 {
				base += " " + m.styles.syncTag.Render("›") + " " + m.styles.paneTitleAct.Render(truncateText(crumb, room))
			}
		}
		return base
	})
}
