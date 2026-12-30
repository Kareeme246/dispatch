package tui

import (
	"fmt"
	"image/color"

	"charm.land/lipgloss/v2"
)

type rowHighlight func(lipgloss.Style) lipgloss.Style

func colourHex(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
}

func (s styles) highlighted(style lipgloss.Style) lipgloss.Style {
	foreground := style.GetForeground()
	if _, unset := foreground.(lipgloss.NoColor); unset || colourHex(foreground) == colourHex(s.rowNormal.GetForeground()) {
		return s.rowSelected
	}
	background := s.theme.Surface1
	return style.
		Foreground(lipgloss.Color(s.readable(colourHex(foreground), background))).
		Background(lipgloss.Color(background))
}

func (s styles) onRowSelected(style lipgloss.Style) lipgloss.Style {
	return style.Background(lipgloss.Color(s.theme.Surface1))
}

func (s styles) highlightedRow() styles {
	row := s
	row.theme.PanelBg = s.theme.Surface1
	row.rowNormal = s.rowSelected
	row.rowMuted = s.highlighted(s.rowMuted)
	row.checkEnabled = s.highlighted(s.checkEnabled)
	row.checkDisabled = s.highlighted(s.checkDisabled)
	row.tintBackground = true
	return row
}
