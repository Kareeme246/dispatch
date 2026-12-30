package tui

import (
	"fmt"

	"charm.land/lipgloss/v2"
)

const detailMinBodyRows = 4

func layoutDetailPane(st styles, width int, height int, header []string, body []string, scroll *int) (lines []string, overflow bool) {
	if len(header) > 1 && height-len(header) < detailMinBodyRows {
		header, body = header[:1], append(append([]string(nil), header[1:]...), body...)
	}
	available := maxInt(1, height-len(header))
	bodyRows := available
	showIndicator := false
	if len(body) > available && available > 1 {
		bodyRows = available - 1
		showIndicator = true
	}
	maxScroll := maxInt(0, len(body)-bodyRows)
	*scroll = maxInt(0, minInt(*scroll, maxScroll))
	end := minInt(len(body), *scroll+bodyRows)

	clamp := lipgloss.NewStyle().MaxWidth(width).MaxHeight(1)
	lines = make([]string, 0, height)
	for _, l := range header {
		lines = append(lines, clamp.Render(l))
	}
	for _, l := range body[*scroll:end] {
		lines = append(lines, clamp.Render(l))
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	if showIndicator {
		lines[height-1] = clamp.Render(st.syncTag.Render(fmt.Sprintf("↕ lines %d-%d of %d", *scroll+1, end, len(body))))
	}
	return lines[:height], len(body) > available
}
