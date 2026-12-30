package tui

import (
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	contextQuestion     = "would you like to add additional context?"
	maxContextRunes     = 16000
	maxContextFieldRow  = 8
	contextFieldMinRows = 2
	contextPreviewRunes = 24
)

func newContextInput() textarea.Model {
	ta := newFormTextarea("optional", maxContextRunes, 36, 4)
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("shift+enter", "ctrl+j", "alt+enter"))
	return ta
}

func (w *dispatchWizard) typedContext() string {
	return strings.TrimSpace(w.contextInput.Value())
}

func contextSummary(text string) string {
	if summary := strings.Join(strings.Fields(text), " "); summary != "" {
		return summary
	}
	return "none"
}

func (w *dispatchWizard) updateContextStep(msg tea.Msg) (done bool, cancelled bool, req model.DispatchRequest, cmd tea.Cmd) {
	if keyMsg, ok := msg.(tea.KeyMsg); ok {
		key := keyMsg.String()
		switch key {
		case "ctrl+x":
			return false, true, model.DispatchRequest{}, nil
		case "enter":
			w.req.Context = w.typedContext()
			return w.advance()
		case "esc":
			w.goBack()
			return false, false, model.DispatchRequest{}, nil
		case "pgdown":
			w.issueScroll += 4
			return false, false, model.DispatchRequest{}, nil
		case "pgup":
			w.issueScroll = maxInt(0, w.issueScroll-4)
			return false, false, model.DispatchRequest{}, nil
		}
	}
	w.contextInput, cmd = w.contextInput.Update(msg)
	return false, false, model.DispatchRequest{}, cmd
}

func contextQuestionLines(width int) []string {
	return wrapText(contextQuestion, maxInt(10, width-3))
}

func (w *dispatchWizard) renderContextStep(st styles, width int, budget int) []string {
	questionLines := contextQuestionLines(width)
	out := make([]string, 0, len(questionLines)+maxContextFieldRow)
	for _, line := range questionLines {
		out = append(out, "   "+st.stepCurrent.Render(line))
	}
	rows := minInt(maxContextFieldRow, maxInt(contextFieldMinRows, budget-len(out)))
	return append(out, renderPaneTextArea(st, &w.contextInput, maxInt(16, width-4), rows, true)...)
}

func renderContextSection(st styles, run model.Run, innerWidth int) []string {
	text := run.AdditionalContext()
	if text == "" {
		return nil
	}
	indent := strings.Repeat(" ", detailIndentWidth)
	out := []string{st.sectionLabel.Render("◆ CONTEXT")}
	for _, line := range wrapText(text, maxInt(10, innerWidth-detailIndentWidth)) {
		out = append(out, indent+st.detailValue.Render(line))
	}
	return out
}
