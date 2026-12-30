package tui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"
)

const (
	overlayWidthCompact  = 68
	overlayWidthStandard = 76
	overlayRoomyHeight   = 18
	overlayWidthWide     = 96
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
	fixedBody    bool
	boxWidth     int
	maxHeight    int
	scroll       *int
	focusLine    int
}

func resolveOverlayWidths(preferred int, maxWidth int) (int, int) {
	boxWidth := preferred
	if boxWidth <= 0 {
		boxWidth = overlayWidthStandard
	}
	if maxWidth > 0 && maxWidth-4 < boxWidth {
		boxWidth = maxInt(1, maxWidth-4)
	}
	return boxWidth, maxInt(1, boxWidth-2)
}

func overlayPadLine(st styles, line string, innerWidth int) string {
	if innerWidth <= 0 {
		return ""
	}
	line = strings.ReplaceAll(line, "\r\n", " ")
	line = strings.ReplaceAll(line, "\n", " ")
	w := lipgloss.Width(line)
	if w > innerWidth {
		line = xansi.Truncate(line, innerWidth, "…")
		w = lipgloss.Width(line)
	}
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

func overlayCapRow(st styles, key, label string) string {
	return st.overlayLine.Render(" ") + st.capFor(capText(key), label, st.overlayLine)
}

type overlayOption struct {
	key, label, short string
}

func overlayOptions(st styles, options []overlayOption, maxHeight int) (rows []string, hint string) {
	if len(options) == 0 {
		return nil, ""
	}
	if maxHeight < overlayRoomyHeight {
		hints := make([]string, 0, len(options))
		for _, option := range options {
			hints = append(hints, keyHint(option.key, option.short))
		}
		return nil, joinHints(hints...)
	}
	rows = append(rows, "")
	for _, option := range options {
		rows = append(rows, overlayCapRow(st, option.key, option.label))
	}
	return rows, ""
}

func overlayButton(label string) string {
	key, name, ok := strings.Cut(strings.TrimSpace(label), " ")
	if !ok {
		return label
	}
	return " " + capText(key) + " " + name + " "
}

func overlayHintLine(hint string, width int, buttons ...string) string {
	taken := make(map[string]bool, len(buttons))
	for _, button := range buttons {
		key, _, _ := strings.Cut(strings.TrimSpace(button), " ")
		taken[capText(key)] = key != ""
	}
	var parts []string
	for _, part := range strings.Split(strings.ReplaceAll(hint, "  ", hintSeparator), hintSeparator) {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		first, _, _ := strings.Cut(p, " ")
		last := first
		if idx := strings.LastIndex(p, " "); idx >= 0 {
			last = p[idx+1:]
		}
		matches := func(keys string) bool {
			return slices.ContainsFunc(strings.Split(keys, "/"), func(key string) bool { return taken[capText(key)] })
		}
		if !matches(first) && !matches(last) {
			parts = append(parts, p)
		}
	}
	for len(parts) > 1 && lipgloss.Width(joinHints(parts...)) > width {
		parts = parts[:len(parts)-1]
	}
	return joinHints(parts...)
}

func renderActionBar(st styles, innerWidth int, primaryLabel string, cancelLabel string) string {
	primaryLabel, cancelLabel = overlayButton(primaryLabel), overlayButton(cancelLabel)
	var row string
	switch {
	case primaryLabel != "" && cancelLabel != "":
		row = st.overlayBtnPrim.Render(primaryLabel) + st.overlayLine.Render("  ") + st.overlayBtnSec.Render(cancelLabel)
	case primaryLabel != "":
		row = st.overlayBtnPrim.Render(primaryLabel)
	case cancelLabel != "":
		row = st.overlayBtnSec.Render(cancelLabel)
	default:
		return ""
	}
	rw := lipgloss.Width(row)
	if rw >= innerWidth {
		return overlayPadLine(st, row, innerWidth)
	}
	left := (innerWidth - rw) / 2
	right := innerWidth - rw - left
	return st.overlayLine.Render(strings.Repeat(" ", left)) + row + st.overlayLine.Render(strings.Repeat(" ", right))
}

func renderOverlayFrame(st styles, spec overlaySpec) string {
	boxWidth := spec.boxWidth
	if boxWidth <= 0 {
		boxWidth = overlayWidthStandard
	}
	innerWidth := maxInt(1, boxWidth-2)
	spec.hint = overlayHintLine(spec.hint, innerWidth-1, spec.primaryLabel, spec.cancelLabel)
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
		lines = append(lines, overlayPadLine(st, renderOverlayTabBar(st, spec.tabs, innerWidth), innerWidth))
	}
	lines = append(lines, renderOverlayRule(st, innerWidth))
	lines = append(lines, overlayBlankLine(st, innerWidth))

	preLines := len(lines)
	postLines := 0
	if st.overlayToast != "" && slices.ContainsFunc(spec.statusLines, func(line string) bool { return strings.Contains(line, st.overlayToast) }) {
		st.overlayToast = ""
	}
	if spec.hint != "" || spec.fixedBody {
		postLines++
	}
	if spec.primaryLabel != "" || spec.cancelLabel != "" {
		postLines++
	}
	if st.overlayToast != "" {
		postLines++
	}

	bodyLines := spec.body
	statusLines := spec.statusLines
	available := maxInt(minBody, len(bodyLines)+len(statusLines))
	if spec.fixedBody {
		available = minBody
	}
	if spec.maxHeight > 0 {
		room := maxInt(1, spec.maxHeight-2-preLines-postLines)
		if spec.fixedBody {
			available = minInt(minBody, room)
		} else {
			available = room
		}
		if len(statusLines) > 0 && len(statusLines) >= available {
			if available > 1 {
				statusLines = statusLines[:available-1]
			} else {
				statusLines = nil
			}
		}
	}
	bodyAvailable := maxInt(1, available-len(statusLines))
	padTarget := minInt(minBody-len(statusLines), bodyAvailable)
	if padTarget < 0 {
		padTarget = 0
	}

	visibleBody := bodyAvailable
	showIndicator := false
	if len(bodyLines) > bodyAvailable && bodyAvailable > 1 {
		visibleBody = bodyAvailable - 1
		showIndicator = true
	}
	scroll := maxInt(0, minInt(spec.focusLine+2-visibleBody, len(bodyLines)-visibleBody))
	if spec.scroll != nil {
		maxScroll := maxInt(0, len(bodyLines)-visibleBody)
		scroll = maxInt(0, minInt(*spec.scroll, maxScroll))
		*spec.scroll = scroll
	}
	end := minInt(len(bodyLines), scroll+visibleBody)

	content := make([]string, 0, maxInt(minBody, len(bodyLines)+len(statusLines)))
	for _, b := range bodyLines[scroll:end] {
		if b == "" {
			content = append(content, overlayBlankLine(st, innerWidth))
			continue
		}
		content = append(content, overlayPadLine(st, b, innerWidth))
	}
	if showIndicator {
		indicator := st.syncTag.Render(fmt.Sprintf("↕ lines %d-%d of %d", scroll+1, end, len(bodyLines)))
		content = append(content, overlayPadLine(st, indicator, innerWidth))
	} else {
		for len(content) < padTarget {
			content = append(content, overlayBlankLine(st, innerWidth))
		}
	}
	for _, s := range statusLines {
		if s == "" {
			content = append(content, overlayBlankLine(st, innerWidth))
			continue
		}
		content = append(content, overlayPadLine(st, s, innerWidth))
	}
	lines = append(lines, content...)
	if st.overlayToast != "" {
		label := "✓ " + st.overlayToast
		style := st.overlayDone
		if st.overlayToastErr {
			label = "✗ " + st.overlayToast
			style = st.overlayErr
		}
		lines = append(lines, overlayPadLine(st, style.Render(" "+truncateText(label, maxInt(4, innerWidth-2))), innerWidth))
	}

	if spec.hint != "" {
		lines = append(lines, overlayPadLine(st, st.overlayHint.Render(truncateText(" "+spec.hint, innerWidth)), innerWidth))
	} else if spec.fixedBody {
		lines = append(lines, overlayBlankLine(st, innerWidth))
	}
	if spec.primaryLabel != "" || spec.cancelLabel != "" {
		lines = append(lines, renderActionBar(st, innerWidth, spec.primaryLabel, spec.cancelLabel))
	}

	if spec.maxHeight > 0 {
		maxContent := maxInt(1, spec.maxHeight-2)
		if len(lines) > maxContent {
			lines = lines[:maxContent]
		}
	}
	return st.overlayBox.Width(boxWidth).Render(lipgloss.JoinVertical(lipgloss.Left, lines...))
}

func renderOverlayCenter(width int, height int, box string) string {
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
}
