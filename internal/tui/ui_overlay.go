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
	overlayStatusLines   = 3
	overlayChromeRows    = 8
	overlayShortChrome   = 5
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
	fullHeight   bool
	boxWidth     int
	maxHeight    int
	scroll       *int
	focusLine    int
	cursorLine   int
}

func resolveOverlayWidths(preferred int, maxWidth int) (int, int) {
	boxWidth := preferred
	if boxWidth <= 0 {
		boxWidth = overlayWidthStandard
	}
	if maxWidth > 0 && maxWidth < stackedBelowWidth {
		boxWidth = minInt(boxWidth, maxWidth)
	} else if maxWidth > 0 && maxWidth-4 < boxWidth {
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

func overlayCapRow(st styles, key, label string, innerWidth, hang int) string {
	lines := wrapText(label, maxInt(1, innerWidth-hang-lipgloss.Width(st.capFor(capText(key), "", st.overlayLine))-1))
	for i, line := range lines {
		lead := " "
		if i > 0 {
			lead += strings.Repeat(" ", hang)
		}
		if i == len(lines)-1 {
			lines[i] = st.overlayLine.Render(lead) + st.capFor(capText(key), line, st.overlayLine)
			continue
		}
		lines[i] = st.overlayLine.Render(lead + line)
	}
	return strings.Join(lines, "\n")
}

func overlayNote(style lipgloss.Style, text string, innerWidth int) string {
	if lipgloss.Width(text) <= innerWidth && !strings.Contains(text, "\n") {
		return style.Render(text)
	}
	body := strings.TrimLeft(text, " ")
	lead := text[:len(text)-len(body)]
	lines := wrapText(body, maxInt(1, innerWidth-lipgloss.Width(lead)))
	for i, line := range lines {
		lines[i] = style.Render(lead + line)
	}
	return strings.Join(lines, "\n")
}

func overlayStatus(style lipgloss.Style, text string, innerWidth int) string {
	lines := strings.Split(overlayNote(style, text, innerWidth-1), "\n")
	if len(lines) > overlayStatusLines {
		rest := strings.TrimSpace(xansi.Strip(strings.Join(lines[overlayStatusLines-1:], " ")))
		lines = append(lines[:overlayStatusLines-1], style.Render(" "+truncateText(rest, maxInt(1, innerWidth-2))))
	}
	return strings.Join(lines, "\n")
}

func splitOverlayRows(rows []string, focus int, dropBlank bool) ([]string, int) {
	out := make([]string, 0, len(rows))
	at := focus
	for i, row := range rows {
		if row == "" && dropBlank {
			if i < focus {
				at--
			}
			continue
		}
		parts := strings.Split(row, "\n")
		if i < focus {
			at += len(parts) - 1
		}
		out = append(out, parts...)
	}
	return out, at
}

func overlayRoom(maxHeight int) int {
	if maxHeight < shortBelowHeight {
		return maxHeight - overlayShortChrome
	}
	return maxHeight - overlayChromeRows
}

func scrollOverlay(key string, scroll *int) {
	switch key {
	case "j", "down":
		*scroll++
	case "k", "up":
		*scroll = maxInt(0, *scroll-1)
	}
}

func overlayFocusLine(body []string) int {
	return slices.IndexFunc(body, func(line string) bool { return strings.Contains(line, "▸ ") })
}

func overlayInputLine(st styles, body []string, focusLine int) int {
	bar := st.fieldBarActive.Render("┃")
	for i := maxInt(0, focusLine); i < len(body); i++ {
		if strings.Contains(body[i], bar) {
			return i
		}
	}
	return focusLine
}

type overlayOption struct {
	key, label, short string
}

func overlayOptions(st styles, options []overlayOption, innerWidth, maxHeight int) (rows []string, hint string) {
	if len(options) == 0 {
		return nil, ""
	}
	if maxHeight < overlayRoomyHeight {
		hints := make([]string, 0, len(options))
		for _, option := range options {
			hints = append(hints, keyHint(option.key, option.short))
		}
		if hint = joinHints(hints...); lipgloss.Width(hint) < innerWidth {
			return nil, hint
		}
	}
	rows = append(rows, "")
	for _, option := range options {
		rows = append(rows, overlayCapRow(st, option.key, option.label, innerWidth, 0))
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

func overlayButtons(st styles, maxWidth int, primaryLabel, cancelLabel string) string {
	primaryLabel, cancelLabel = overlayButton(primaryLabel), overlayButton(cancelLabel)
	gap := "  "
	if lipgloss.Width(primaryLabel+gap+cancelLabel) > maxWidth {
		primaryLabel, cancelLabel, gap = strings.TrimSpace(primaryLabel), strings.TrimSpace(cancelLabel), " "
	}
	switch {
	case primaryLabel != "" && cancelLabel != "":
		return st.overlayBtnPrim.Render(primaryLabel) + st.overlayLine.Render(gap) + st.overlayBtnSec.Render(cancelLabel)
	case primaryLabel != "":
		return st.overlayBtnPrim.Render(primaryLabel)
	case cancelLabel != "":
		return st.overlayBtnSec.Render(cancelLabel)
	default:
		return ""
	}
}

func renderActionBar(st styles, innerWidth int, primaryLabel string, cancelLabel string) string {
	row := overlayButtons(st, innerWidth, primaryLabel, cancelLabel)
	if row == "" {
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

func overlayHead(st styles, spec overlaySpec, innerWidth int, short bool) []string {
	title, subtitle := "", ""
	if spec.title != "" {
		title = st.overlayTitle.Render(" " + truncateText(spec.title, innerWidth-1))
	}
	if spec.subtitle != "" {
		subtitle = st.overlaySubtitle.Render(" " + truncateText(spec.subtitle, innerWidth-1))
	}
	tabs := ""
	if len(spec.tabs) > 0 {
		tabs = renderOverlayTabBar(st, spec.tabs, innerWidth)
	}
	if short {
		if tabs != "" {
			return []string{overlayPadLine(st, tabs, innerWidth)}
		}
		return []string{overlayPadLine(st, title+st.overlayLine.Render(" ")+subtitle, innerWidth)}
	}
	var lines []string
	for _, line := range []string{title, subtitle, tabs} {
		if line != "" {
			lines = append(lines, overlayPadLine(st, line, innerWidth))
		}
	}
	return append(lines, renderOverlayRule(st, innerWidth), overlayBlankLine(st, innerWidth))
}

func overlayActions(st styles, spec overlaySpec, innerWidth int, short bool) []string {
	bar := renderActionBar(st, innerWidth, spec.primaryLabel, spec.cancelLabel)
	hint := st.overlayHint.Render(truncateText(" "+spec.hint, innerWidth))
	if short && spec.hint != "" && bar != "" {
		beside := overlayButtons(st, innerWidth, spec.primaryLabel, spec.cancelLabel)
		if gap := innerWidth - lipgloss.Width(hint) - lipgloss.Width(beside) - 1; gap > 1 {
			return []string{overlayPadLine(st, hint+st.overlayLine.Render(strings.Repeat(" ", gap))+beside, innerWidth)}
		}
	}
	var lines []string
	if spec.hint != "" {
		lines = append(lines, overlayPadLine(st, hint, innerWidth))
	} else if spec.fixedBody && !short {
		lines = append(lines, overlayBlankLine(st, innerWidth))
	}
	if bar != "" {
		lines = append(lines, bar)
	}
	return lines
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

	short := spec.maxHeight > 0 && spec.maxHeight < shortBelowHeight
	keepRows := 1
	if short {
		keepRows = 2
	}
	if spec.fullHeight && spec.maxHeight > 0 {
		minBody = spec.maxHeight
	}
	focusLine := spec.focusLine
	if focusLine == 0 {
		focusLine = overlayFocusLine(spec.body)
	}
	cursorLine, focusRows := spec.cursorLine, 3
	if cursorLine == 0 {
		cursorLine, focusRows = overlayInputLine(st, spec.body, focusLine), 2
	}
	_, cursorLine = splitOverlayRows(spec.body, cursorLine, short)
	spec.body, focusLine = splitOverlayRows(spec.body, focusLine, short)
	spec.statusLines, _ = splitOverlayRows(spec.statusLines, 0, short)

	lines := overlayHead(st, spec, innerWidth, short)
	actions := overlayActions(st, spec, innerWidth, short)

	preLines := len(lines)
	postLines := 0
	if st.overlayToast != "" && slices.ContainsFunc(spec.statusLines, func(line string) bool { return strings.Contains(line, st.overlayToast) }) {
		st.overlayToast = ""
	}
	postLines += len(actions)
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
		statusLines = statusLines[:minInt(len(statusLines), maxInt(0, available-keepRows))]
	}
	bodyAvailable := maxInt(1, available-len(statusLines))
	padTarget := minInt(minBody-len(statusLines), bodyAvailable)
	if padTarget < 0 {
		padTarget = 0
	}

	visibleBody := bodyAvailable
	showIndicator := false
	if len(bodyLines) > bodyAvailable && bodyAvailable > keepRows {
		visibleBody = bodyAvailable - 1
		showIndicator = true
	}
	scroll := maxInt(focusLine+minInt(0, focusRows-visibleBody), cursorLine+1-visibleBody)
	scroll = maxInt(0, minInt(scroll, len(bodyLines)-visibleBody))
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
		indicator := fmt.Sprintf("↕ lines %d-%d of %d", scroll+1, end, len(bodyLines))
		if spec.scroll != nil && !strings.Contains(spec.hint, "scroll") {
			indicator = joinHints(indicator, "j/k scroll")
		}
		content = append(content, overlayPadLine(st, st.syncTag.Render(indicator), innerWidth))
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

	lines = append(lines, actions...)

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
