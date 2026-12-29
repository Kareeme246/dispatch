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

func renderFooterBar(st styles, width int, line footerLine, toastText string, toastErr bool, toastCLI string, detailsHint string) string {
	if width <= 0 {
		return ""
	}
	if toastText == "" {
		return st.footerKeys.Width(width).MaxHeight(1).Render(line.spread(width))
	}
	if toastErr {
		return joinFooterPill(st, width, line, st.toastErrPill, "✗ "+toastText, detailsHint, true)
	}
	label := "✓ " + toastText
	if toastCLI != "" {
		label += " · " + toastCLI
	}
	return joinFooterPill(st, width, line, st.toastInfoPill, label, detailsHint, false)
}

func joinFooterPill(st styles, width int, line footerLine, style lipgloss.Style, label, detailsHint string, alwaysDetails bool) string {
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
	left := st.footerKeys.Render(line.joined(hintBudget))
	gap := maxInt(1, width-lipgloss.Width(left)-pillW)
	return left + strings.Repeat(" ", gap) + pill
}
