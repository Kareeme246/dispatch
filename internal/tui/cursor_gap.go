package tui

const cursorMarkGlyph = "›"

func (s styles) cursorGap(marked bool) string {
	if marked {
		return s.rowMuted.Render(cursorMarkGlyph)
	}
	return " "
}
