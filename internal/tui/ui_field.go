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
	rendered := fieldStyle.Width(boxW).Render(in.View())
	return overlayPadLine(st, st.overlayLine.Render("   ")+bar+rendered, innerWidth)
}

func renderOverlayTextareaField(st styles, ta *textarea.Model, innerWidth int, focused bool) []string {
	ta.SetStyles(st.textareaStyles)
	boxW := maxInt(16, innerWidth-6)
	ta.SetWidth(maxInt(10, boxW-2))
	bar := st.fieldBarInactive.Render("│")
	fieldStyle := st.fieldBlurred
	if focused {
		bar = st.fieldBarActive.Render("┃")
		fieldStyle = st.fieldFocused
	}
	rawLines := strings.Split(ta.View(), "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		rendered := fieldStyle.Width(boxW).Render(line)
		out = append(out, overlayPadLine(st, st.overlayLine.Render("   ")+bar+rendered, innerWidth))
	}
	return out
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
