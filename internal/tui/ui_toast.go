package tui

import (
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	toastDurationInfo = 4 * time.Second
	toastDurationErr  = 8 * time.Second
)

func renderFooterBar(st styles, width int, hints string, toastText string, toastErr bool, toastCLI string, detailsHint string) string {
	if width <= 0 {
		return ""
	}
	if toastText == "" {
		return st.footerKeys.Width(width).MaxHeight(1).Render(fitHints(hints, width))
	}
	if toastErr {
		return joinFooterPill(st, width, hints, st.toastErrPill, "✗ "+toastText, detailsHint, true)
	}
	label := "✓ " + toastText
	if toastCLI != "" {
		label += " · " + toastCLI
	}
	return joinFooterPill(st, width, hints, st.toastInfoPill, label, detailsHint, false)
}

func joinFooterPill(st styles, width int, hints string, style lipgloss.Style, label, detailsHint string, alwaysDetails bool) string {
	details := ""
	if detailsHint != "" {
		details = " " + st.footerKeys.Render(detailsHint)
	}
	pill := style.Render(label)
	if lipgloss.Width(pill)+lipgloss.Width(details) >= width-8 {
		pillW := width - lipgloss.Width(details)
		return style.Width(pillW).MaxHeight(1).Render(truncateText(label, maxInt(8, pillW-4))) + details
	}
	if alwaysDetails {
		pill += details
	}
	pillW := lipgloss.Width(pill)

	hintBudget := width - pillW - 2
	left := st.footerKeys.Render(fitHints(hints, hintBudget))
	gap := maxInt(1, width-lipgloss.Width(left)-pillW)
	return left + strings.Repeat(" ", gap) + pill
}

func (m *Model) detailFooterHints() string {
	switch {
	case m.runDetail != nil:
		var h []string
		if act, ok := m.runDetail.run.PendingAction(); ok {
			label := "answer"
			if act.Kind == model.ActionOpenBoard || act.Kind == model.ActionOpenReview {
				label = act.Label
			}
			h = append(h, m.keys.hint(ctxDetail, actOpen, label))
		}
		if m.runDetail.canFocus() {
			h = append(h, m.keys.hint(ctxDetail, actJumpToBlock, "jump to block"))
		}
		if m.runDetail.errorText() != "" {
			h = append(h, m.keys.hint(ctxDetail, actCopyError, "copy error"))
		}
		if m.runDetail.canSuspend() {
			h = append(h, m.keys.hint(ctxDetail, actSuspend, "suspend"))
		}
		if m.runDetail.canResume() {
			h = append(h, m.keys.hint(ctxDetail, actResume, "resume"))
		}
		if m.runDetail.canStartReview() {
			h = append(h, m.keys.hint(ctxDetail, actStartReview, "review"))
		}
		if m.runDetail.canOpenPR() {
			h = append(h, m.keys.hint(ctxDetail, actOpenBrowser, "open PR"))
		}
		if m.runDetail.overflow {
			h = append(h, m.keys.pairHint(ctxDetail, actScrollDown, actScrollUp, "scroll"))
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
		var h []string
		if m.issueDetail.resolvedURL() != "" {
			h = append(h, m.keys.hint(ctxDetail, actOpenBrowser, "open link"))
		}
		if m.issueDetail.overflow {
			h = append(h, m.keys.pairHint(ctxDetail, actScrollDown, actScrollUp, "scroll"))
		}
		h = append(h,
			m.keys.hint(ctxDetail, actDispatch, "dispatch"),
			m.keys.hint(ctxDetail, actBack, "back"),
			m.keys.hint(ctxMain, actHelp, "keys"),
		)
		return joinHints(h...)
	case m.projectInfo != nil:
		var h []string
		if m.projectInfo.overflow {
			h = append(h, m.keys.pairHint(ctxDetail, actScrollDown, actScrollUp, "scroll"))
		}
		h = append(h,
			m.keys.hint(ctxDetail, actSettings, "settings"),
			m.keys.hint(ctxDetail, actBack, "back"),
			m.keys.hint(ctxMain, actHelp, "keys"),
		)
		return joinHints(h...)
	default:
		return joinHints(m.keys.hint(ctxDetail, actBack, "back"), m.keys.hint(ctxMain, actHelp, "keys"))
	}
}

func (m *Model) footerHints() string {
	switch {
	case m.wizard != nil:
		return m.wizard.footerHintFor(m.computeLayout().mainInnerW)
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
		return m.issuesFooterHints()
	case m.inboxFocused():
		return m.inboxFooterHints()
	default:
		inboxHint := ""
		if m.inboxVisible() {
			inboxHint = m.keys.hint(ctxMain, actFocusInbox, "needs you")
		}
		tabsHint := ""
		if !m.inOverview() {
			tabsHint = m.keys.pairHint(ctxMain, actPrevTab, actNextTab, "tabs")
		}
		return joinHints(
			inboxHint,
			m.keys.hint(ctxMain, actOpen, "open"),
			m.runsTabActionHint(),
			m.agentsNewAgentHint(),
			m.keys.hint(ctxMain, actPrune, "prune"),
			m.keys.hint(ctxMain, actInfo, "info"),
			tabsHint,
			m.keys.hint(ctxMain, actMessages, "messages"),
			m.keys.hint(ctxMain, actBack, "projects"),
			m.keys.hint(ctxMain, actSettings, "settings"),
			m.keys.hint(ctxMain, actRefresh, "refresh"),
			m.keys.hint(ctxMain, actHelp, "keys"),
			m.keys.hint(ctxMain, actQuit, "quit"),
		)
	}
}
