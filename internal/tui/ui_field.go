package tui

import (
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
	rendered := fieldStyle.Width(boxW).Render(in.View())
	return overlayPadLine(st, st.overlayLine.Render("   ")+bar+rendered, innerWidth)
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
