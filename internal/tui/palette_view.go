package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"
)

const (
	paletteMaxRows     = 20
	paletteChrome      = 6
	paletteTallView    = 30
	paletteShortChrome = 4
	paletteTitlePad    = 3
	paletteRightMin    = 12
	paletteNoteGap     = 3
)

type paletteLine struct {
	text  string
	entry int
}

func (m *Model) renderPaletteOver(screen string, lay layoutMetrics) string {
	lines := strings.Split(xansi.Strip(screen), "\n")
	for i, line := range lines {
		lines[i] = m.styles.screenDim.Render(line)
	}
	top := 1
	if lay.height >= paletteTallView {
		top = 3
	}
	room := lay.height - top - 1
	if lay.height < shortBelowHeight {
		top, room = 0, lay.height
	}
	boxWidth, _ := resolveOverlayWidths(overlayWidthStandard, lay.width)
	box := m.renderPalette(boxWidth, room)
	canvas := lipgloss.NewCanvas(lay.width, lay.height)
	canvas.Compose(lipgloss.NewCompositor(
		lipgloss.NewLayer(strings.Join(lines, "\n")),
		lipgloss.NewLayer(box).X((lay.width-boxWidth)/2).Y(top).Z(1),
	))
	return canvas.Render()
}

func (m *Model) renderPalette(boxWidth, maxHeight int) string {
	st, p := m.styles, m.palette
	inner := boxWidth - 2
	entries := m.paletteEntries()
	short := m.height < shortBelowHeight
	chrome := paletteChrome
	if short {
		chrome = paletteShortChrome
	}
	rows := maxInt(1, minInt(paletteMaxRows, maxHeight-chrome))
	list, more := m.paletteWindow(entries, inner, rows)

	lines := []string{m.renderPaletteInput(inner), renderOverlayRule(st, inner)}
	for _, line := range list {
		lines = append(lines, overlayPadLine(st, line, inner))
	}
	rule := renderOverlayRule(st, inner)
	if more != "" {
		label := st.overlayMuted.Render(" " + more + " ")
		rule = renderOverlayRule(st, maxInt(0, inner-lipgloss.Width(label)-2)) + label + renderOverlayRule(st, 2)
	}
	foot := ""
	if p.note != "" {
		foot = st.overlayWarn.Render(" " + truncateText(p.note, inner-2))
	} else if entry, ok := findEntry(entries, p.selected); ok && entry.cli != "" {
		foot = st.overlayMuted.Render(" cli: ") + st.overlayAuto.Render(truncateText(entry.cli, inner-7))
	}
	switch {
	case !short:
		lines = append(lines, rule, overlayPadLine(st, foot, inner))
	case p.note != "":
		lines[1] = overlayPadLine(st, foot, inner)
	default:
		lines[1] = rule
	}
	return st.overlayBox.Width(boxWidth).Render(strings.Join(lines, "\n"))
}

func findEntry(entries []paletteEntry, id string) (paletteEntry, bool) {
	for _, entry := range entries {
		if entry.id == id {
			return entry, true
		}
	}
	return paletteEntry{}, false
}

func (m *Model) renderPaletteInput(inner int) string {
	st, p := m.styles, m.palette
	action := "close"
	if p.input.Value() != "" {
		action = "clear"
	}
	exit := st.capFor("esc", action, st.overlayLine) + st.overlayLine.Render(" ")
	lead := st.overlayTabBadge.Render(" › ")
	width := maxInt(1, inner-lipgloss.Width(exit)-lipgloss.Width(lead)-2)
	p.input.SetStyles(st.bareInputStyles())
	p.input.SetWidth(width)
	p.input.Placeholder = truncateText(palettePlaceholder, width)
	field := lead + p.input.View()
	gap := maxInt(1, inner-lipgloss.Width(field)-lipgloss.Width(exit))
	return field + st.overlayLine.Render(strings.Repeat(" ", gap)) + exit
}

func (m *Model) paletteWindow(entries []paletteEntry, inner, rows int) ([]string, string) {
	st, p := m.styles, m.palette
	if len(entries) == 0 {
		return []string{st.overlayMuted.Render("   Nothing matches")}, ""
	}
	lines := m.paletteLines(entries, inner)
	at := 0
	for i, line := range lines {
		if line.entry >= 0 && entries[line.entry].id == p.selected {
			at = i
		}
	}
	first := at
	for first > 0 && lines[first-1].entry < 0 {
		first--
	}
	p.offset = clampScrollWindow(at, p.offset, len(lines), rows)
	if at-first < rows {
		p.offset = minInt(p.offset, first)
	}
	if p.offset > 0 && lines[p.offset].text == "" {
		p.offset++
	}
	end := minInt(len(lines), p.offset+rows)
	above, below := 0, 0
	out := make([]string, 0, rows)
	for i, line := range lines {
		switch {
		case i >= p.offset && i < end:
			out = append(out, line.text)
		case line.entry >= 0 && i < p.offset:
			above++
		case line.entry >= 0:
			below++
		}
	}
	last := len(out)
	for last > 0 && lines[p.offset+last-1].entry < 0 {
		last--
	}
	clear(out[last:])
	for len(out) < minInt(rows, len(lines)) {
		out = append(out, "")
	}
	switch {
	case below > 0:
		return out, fmt.Sprintf("%d more ↓", below)
	case above > 0:
		return out, fmt.Sprintf("%d more ↑", above)
	default:
		return out, ""
	}
}

func (m *Model) paletteLines(entries []paletteEntry, inner int) []paletteLine {
	st := m.styles
	lines := make([]paletteLine, 0, len(entries)+6)
	group := ""
	for i, entry := range entries {
		if entry.group != group {
			if group != "" {
				lines = append(lines, paletteLine{entry: -1})
			}
			group = entry.group
			style := st.overlaySection
			if group == agentGroupTitles[groupNeedsYou] {
				style = st.overlayPeach
			}
			lines = append(lines, paletteLine{text: style.Render(" " + truncateText(group, inner-2)), entry: -1})
		}
		lines = append(lines, paletteLine{text: m.renderPaletteEntry(entry, inner, entry.id == m.palette.selected), entry: i})
	}
	return lines
}

func (m *Model) renderPaletteEntry(entry paletteEntry, inner int, selected bool) string {
	st := m.styles
	row, hit, muted, keyCap := st.overlayLine, st.overlayTabBadge, st.overlayMuted, st.keyCap
	if entry.refused != "" {
		row, muted = st.overlayDim, st.overlayDim
	}
	if selected {
		row, hit, muted, keyCap = st.rowSelected, st.overlayRowSel, st.highlighted(st.rowMuted), st.keyCapRaised
	}
	right := ""
	room := inner - paletteTitlePad - 1
	switch {
	case entry.key != "":
		right = keyCap.Render(capText(entry.key))
	case entry.refused != "":
		right = muted.Render(truncateText(entry.refused, maxInt(paletteRightMin, room/2)))
	case entry.note != "":
		note, hits := entry.fitNote(room)
		right = renderHits(truncateText(note, maxInt(paletteRightMin, room/2)), hits, muted, hit)
	}
	title := truncateText(entry.title, maxInt(1, room-lipgloss.Width(right)-paletteNoteGap))
	line := row.Render(strings.Repeat(" ", paletteTitlePad)) + renderHits(title, entry.titleHits, row, hit)
	gap := maxInt(1, inner-lipgloss.Width(line)-lipgloss.Width(right)-1)
	return line + row.Render(strings.Repeat(" ", gap)) + right + row.Render(" ")
}
