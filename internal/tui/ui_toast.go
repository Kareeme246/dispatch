package tui

import (
	"strings"
	"time"

	"charm.land/lipgloss/v2"
)

const (
	toastDurationInfo = 4 * time.Second
	toastDurationErr  = 8 * time.Second
)

func renderFooterBar(st styles, width int, hints string, toastText string, toastErr bool, toastCLI string) string {
	if width <= 0 {
		return ""
	}
	if toastText == "" {
		return st.footerKeys.Width(width).MaxHeight(1).Render(truncateText(hints, width))
	}

	var pill string
	if toastErr {
		pill = st.toastErrPill.Render("✗ " + toastText)
	} else {
		label := "✓ " + toastText
		if toastCLI != "" {
			label += " · " + toastCLI
		}
		pill = st.toastInfoPill.Render(label)
	}
	pillW := lipgloss.Width(pill)
	if pillW >= width-8 {
		maxMsg := maxInt(8, width-4)
		if toastErr {
			return st.toastErrPill.Width(width).MaxHeight(1).Render(truncateText("✗ "+toastText, maxMsg))
		}
		label := "✓ " + toastText
		if toastCLI != "" {
			label += " · " + toastCLI
		}
		return st.toastInfoPill.Width(width).MaxHeight(1).Render(truncateText(label, maxMsg))
	}

	hintBudget := width - pillW - 2
	left := st.footerKeys.Render(truncateText(hints, hintBudget))
	gap := width - lipgloss.Width(left) - pillW
	if gap < 1 {
		gap = 1
	}
	return left + strings.Repeat(" ", gap) + pill
}

func (m *Model) detailFooterHints() string {
	switch {
	case m.runDetail != nil:
		var h []string
		if m.runDetail.canFocus() {
			h = append(h, m.keys.hint(ctxDetail, actJumpToBlock, "jump to block"))
		}
		if m.runDetail.canSuspend() {
			h = append(h, m.keys.hint(ctxDetail, actSuspend, "suspend"))
		}
		if m.runDetail.canResume() {
			h = append(h, m.keys.hint(ctxDetail, actResume, "resume"))
		}
		if m.runDetail.canOpenPR() {
			h = append(h, m.keys.hint(ctxDetail, actOpenBrowser, "open PR"))
		}
		debugLabel := "debug"
		if m.runDetail.showDebug {
			debugLabel = "hide debug"
		}
		h = append(h,
			closeActionHint(m.keys, m.runDetail.run),
			m.keys.hint(ctxDetail, actToggleDebug, debugLabel),
			m.keys.hint(ctxDetail, actBack, "back"),
			m.keys.hint(ctxMain, actHelp, "keys"),
		)
		return joinHints(h...)
	case m.issueDetail != nil:
		return joinHints(
			m.keys.hint(ctxDetail, actDispatch, "dispatch"),
			m.keys.hint(ctxDetail, actOpenBrowser, "open link"),
			m.keys.hint(ctxDetail, actBack, "back"),
			m.keys.hint(ctxMain, actHelp, "keys"),
		)
	case m.projectInfo != nil:
		return joinHints(
			m.keys.hint(ctxDetail, actSettings, "settings"),
			m.keys.hint(ctxDetail, actBack, "back"),
			m.keys.hint(ctxMain, actHelp, "keys"),
		)
	default:
		return joinHints(m.keys.hint(ctxDetail, actBack, "back"), m.keys.hint(ctxMain, actHelp, "keys"))
	}
}

func (m *Model) footerHints() string {
	switch {
	case m.wizard != nil:
		return m.wizard.footerHint()
	case m.hasFocusView():
		return m.detailFooterHints()
	case m.activePane == paneProjects:
		return joinHints(
			m.keys.hint(ctxMain, actOpen, "open"),
			m.keys.hint(ctxMain, actFocusList, "pane"),
			m.keys.hint(ctxMain, actInfo, "info"),
			m.keys.hint(ctxMain, actAddHost, "add host"),
			m.keys.hint(ctxMain, actSettings, "settings"),
			m.keys.hint(ctxMain, actRefresh, "refresh"),
			m.keys.hint(ctxMain, actHelp, "keys"),
			m.keys.hint(ctxMain, actQuit, "quit"),
		)
	case m.isIssuesTab():
		return joinHints(
			m.keys.hint(ctxMain, actOpen, "dispatch"),
			m.keys.hint(ctxMain, actCreateIssue, "new issue"),
			m.keys.hint(ctxMain, actExploreIssue, "explore"),
			m.keys.hint(ctxMain, actOpenBrowser, "open link"),
			m.keys.pairHint(ctxMain, actPrevTab, actNextTab, "tabs"),
			m.keys.hint(ctxMain, actBack, "projects"),
			m.keys.hint(ctxMain, actSettings, "settings"),
			m.keys.hint(ctxMain, actRefresh, "refresh"),
			m.keys.hint(ctxMain, actHelp, "keys"),
			m.keys.hint(ctxMain, actQuit, "quit"),
		)
	default:
		tabsHint := ""
		if !m.inOverview() {
			tabsHint = m.keys.pairHint(ctxMain, actPrevTab, actNextTab, "tabs")
		}
		return joinHints(
			m.keys.hint(ctxMain, actOpen, "open"),
			m.runsTabActionHint(),
			m.keys.hint(ctxMain, actInfo, "info"),
			tabsHint,
			m.keys.hint(ctxMain, actBack, "projects"),
			m.keys.hint(ctxMain, actSettings, "settings"),
			m.keys.hint(ctxMain, actRefresh, "refresh"),
			m.keys.hint(ctxMain, actHelp, "keys"),
			m.keys.hint(ctxMain, actQuit, "quit"),
		)
	}
}
