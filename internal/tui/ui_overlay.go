package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

const (
	overlayWidthCompact  = 68
	overlayWidthStandard = 76
	overlayWidthWide     = 96
	overlayMinWidth      = 44
)

type overlaySpec struct {
	title        string
	subtitle     string
	tabs         []tabItem
	body         []string
	statusLines  []string
	hint         string
	primaryLabel string
	cancelLabel  string
	minBodyLines int
	boxWidth     int
}

func resolveOverlayWidths(preferred int, maxWidth int) (int, int) {
	boxWidth := preferred
	if boxWidth <= 0 {
		boxWidth = overlayWidthStandard
	}
	if maxWidth > 0 && maxWidth-4 < boxWidth {
		boxWidth = maxWidth - 4
	}
	if boxWidth < overlayMinWidth {
		boxWidth = overlayMinWidth
	}
	return boxWidth, boxWidth - 2
}

func overlayPadLine(st styles, line string, innerWidth int) string {
	w := lipgloss.Width(line)
	if w >= innerWidth {
		return line
	}
	return line + st.overlayLine.Render(strings.Repeat(" ", innerWidth-w))
}

func overlayBlankLine(st styles, innerWidth int) string {
	return st.overlayLine.Render(strings.Repeat(" ", innerWidth))
}

func renderOverlayRule(st styles, innerWidth int) string {
	return st.overlayRule.Render(strings.Repeat("─", innerWidth))
}

func renderActionBar(st styles, innerWidth int, primaryLabel string, cancelLabel string) string {
	cancelBtn := st.overlayBtnSec.Render(cancelLabel)
	row := cancelBtn
	if primaryLabel != "" {
		row = st.overlayBtnPrim.Render(primaryLabel) + st.overlayLine.Render("  ") + cancelBtn
	}
	rw := lipgloss.Width(row)
	if rw >= innerWidth {
		return row
	}
	left := (innerWidth - rw) / 2
	right := innerWidth - rw - left
	return st.overlayLine.Render(strings.Repeat(" ", left)) + row + st.overlayLine.Render(strings.Repeat(" ", right))
}

func renderOverlayFrame(st styles, spec overlaySpec) string {
	boxWidth := spec.boxWidth
	if boxWidth < overlayMinWidth {
		boxWidth = overlayWidthStandard
	}
	innerWidth := boxWidth - 2
	minBody := spec.minBodyLines
	if minBody <= 0 {
		minBody = 8
	}

	lines := make([]string, 0, minBody+10)
	if spec.title != "" {
		lines = append(lines, overlayPadLine(st, st.overlayTitle.Render(" "+truncateText(spec.title, innerWidth-1)), innerWidth))
	}
	if spec.subtitle != "" {
		lines = append(lines, overlayPadLine(st, st.overlaySubtitle.Render(" "+truncateText(spec.subtitle, innerWidth-1)), innerWidth))
	}
	if len(spec.tabs) > 0 {
		lines = append(lines, overlayPadLine(st, renderOverlayTabBar(st, spec.tabs), innerWidth))
	}
	lines = append(lines, renderOverlayRule(st, innerWidth))
	lines = append(lines, overlayBlankLine(st, innerWidth))

	content := make([]string, 0, maxInt(minBody, len(spec.body)+len(spec.statusLines)))
	for _, b := range spec.body {
		if b == "" {
			content = append(content, overlayBlankLine(st, innerWidth))
			continue
		}
		content = append(content, overlayPadLine(st, b, innerWidth))
	}
	padTarget := minBody - len(spec.statusLines)
	for len(content) < padTarget {
		content = append(content, overlayBlankLine(st, innerWidth))
	}
	for _, s := range spec.statusLines {
		if s == "" {
			content = append(content, overlayBlankLine(st, innerWidth))
			continue
		}
		content = append(content, overlayPadLine(st, s, innerWidth))
	}
	lines = append(lines, content...)

	if spec.hint != "" {
		lines = append(lines, overlayPadLine(st, st.overlayHint.Render(truncateText(" "+spec.hint, innerWidth)), innerWidth))
	}
	if spec.primaryLabel != "" || spec.cancelLabel != "" {
		lines = append(lines, renderActionBar(st, innerWidth, spec.primaryLabel, spec.cancelLabel))
	}

	return st.overlayBox.Width(boxWidth).Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

func renderOverlayCenter(width int, height int, box string) string {
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
}
