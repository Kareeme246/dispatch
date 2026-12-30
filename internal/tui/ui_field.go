package tui

import (
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
)

func newFormInput(placeholder string, charLimit int, width int) textinput.Model {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = placeholder
	in.CharLimit = charLimit
	if width > 0 {
		in.SetWidth(width)
	}
	in.SetStyles(defaultStyles().inputStyles)
	return in
}

func newFormTextarea(placeholder string, charLimit int, width int, height int) textarea.Model {
	ta := textarea.New()
	ta.Prompt = ""
	ta.ShowLineNumbers = false
	ta.EndOfBufferCharacter = ' '
	ta.Placeholder = placeholder
	ta.CharLimit = charLimit
	ta.MaxHeight = 0
	if width > 0 {
		ta.SetWidth(width)
	}
	if height > 0 {
		ta.SetHeight(height)
	}
	ta.SetStyles(defaultStyles().textareaStyles)
	return ta
}

func renderOverlayFormField(st styles, in *textinput.Model, innerWidth int, focused bool) string {
	in.SetStyles(st.inputStyles)
	boxW := maxInt(16, innerWidth-6)
	in.SetWidth(maxInt(10, boxW-2))
	bar := st.fieldBarInactive.Render("│")
	fieldStyle := st.fieldBlurred
	if focused {
		bar = st.fieldBarActive.Render("┃")
		fieldStyle = st.fieldFocused
	}
	rendered := fieldStyle.Width(boxW).MaxHeight(1).Render(in.View())
	return overlayPadLine(st, st.overlayLine.Render("   ")+bar+rendered, innerWidth)
}

func renderOverlayTextareaField(st styles, ta *textarea.Model, innerWidth int, focused bool) []string {
	bar := st.fieldBarInactive.Render("│")
	if focused {
		bar = st.fieldBarActive.Render("┃")
	}
	out := textareaFieldRows(st, ta, maxInt(16, innerWidth-6), bar, focused)
	for i, row := range out {
		out[i] = overlayPadLine(st, st.overlayLine.Render("   ")+row, innerWidth)
	}
	return out
}

func textareaCursorRow(ta *textarea.Model) int {
	view := *ta
	view.SetVirtualCursor(false)
	cursor := view.Cursor()
	if cursor == nil {
		return 0
	}
	return maxInt(0, minInt(cursor.Y, view.Height()-1))
}

func textareaFieldRows(st styles, ta *textarea.Model, boxW int, bar string, focused bool) []string {
	ta.SetStyles(st.textareaStyles)
	ta.SetWidth(maxInt(8, boxW-2))
	fieldStyle := st.fieldBlurred
	if focused {
		fieldStyle = st.fieldFocused
	}
	rows := strings.Split(ta.View(), "\n")
	for i, row := range rows {
		rows[i] = bar + fieldStyle.Width(boxW).Render(row)
	}
	return rows
}

func renderPaneFormField(st styles, in *textinput.Model, width int, focused bool) string {
	in.SetStyles(st.paneInputStyles)
	boxW := maxInt(14, width-3)
	in.SetWidth(maxInt(8, boxW-2))
	bar := st.paneInputBar(focused).Render("┃")
	fieldStyle := st.fieldBlurred
	if focused {
		fieldStyle = st.fieldFocused
	}
	return " " + bar + fieldStyle.Width(boxW).Render(in.View())
}

func renderPaneTextArea(st styles, ta *textarea.Model, width int, height int, focused bool) []string {
	ta.SetHeight(maxInt(1, height))
	out := textareaFieldRows(st, ta, maxInt(14, width-3), st.paneInputBar(focused).Render("┃"), focused)
	for i, row := range out {
		out[i] = "    " + row
	}
	return out
}
