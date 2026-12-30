package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	messageFieldRows      = 5
	messageFieldRowsShort = 3
	messageStatusRows     = 3
)

type sendMessageModal struct {
	run     model.Run
	input   textarea.Model
	sending bool
	errText string
	req     requestTracker
}

type messageSentMsg struct {
	run model.Run
	res ipc.RunActionResult
	err error
	seq int
}

func refuseSend(t commandTarget) string {
	switch {
	case !canFocusRun(t.run), t.run.Status == model.RunProvisioning:
		return stoppedReason(t.run)
	case t.run.SendRefusal != "":
		return t.run.SendRefusal
	case t.run.Status == model.RunBlocked:
		return "it needs you first; jump to it"
	default:
		return ""
	}
}

func (m *Model) openSendMessage(run model.Run) tea.Cmd {
	if reason := refuseSend(m.forRun(run)); reason != "" {
		m.setToast("Cannot message "+formatRunIssueBadge(run)+": "+reason, true)
		return nil
	}
	if m.daemon == nil {
		m.setToast("Daemon client unavailable", true)
		return nil
	}
	m.setToast("", false)
	input := newFormTextarea("Type a message", 0, 0, messageFieldRows)
	input.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("shift+enter", "ctrl+j", "alt+enter"))
	input.KeyMap.Paste.SetEnabled(false)
	m.sendMessage = &sendMessageModal{run: run, input: input}
	return m.sendMessage.input.Focus()
}

func (m *Model) sendMessageToSelectedRun() tea.Cmd {
	run, ok := m.selectedRunForAction()
	if !ok {
		return nil
	}
	return m.openSendMessage(run)
}

func (m *Model) updateSendMessage(msg tea.Msg) tea.Cmd {
	dialog := m.sendMessage
	press, isKey := msg.(tea.KeyPressMsg)
	if dialog.sending {
		if isKey && press.String() == "esc" {
			dialog.req.cancelNow()
			dialog.sending = false
			dialog.errText = "Stopped waiting. The message may have been sent; jump to check"
		}
		return nil
	}
	if isKey {
		switch press.String() {
		case "esc":
			m.sendMessage = nil
			return nil
		case "enter":
			return dialog.submit(m.daemon)
		}
	}
	if paste, ok := msg.(tea.PasteMsg); ok {
		text, err := model.CleanMessagePart(paste.Content)
		if err != nil {
			dialog.errText = err.Error()
			return nil
		}
		if strings.ContainsRune(text, utf8.RuneError) {
			dialog.errText = "cannot paste U+FFFD here; use dispatch run send"
			return nil
		}
		msg = tea.PasteMsg{Content: text}
	}
	before := dialog.input.Value()
	var cmd tea.Cmd
	dialog.input, cmd = dialog.input.Update(msg)
	if dialog.input.Value() != before {
		dialog.errText = ""
	}
	return cmd
}

func (d *sendMessageModal) submit(api runActor) tea.Cmd {
	text, err := model.CleanMessage(d.input.Value())
	if err != nil {
		d.errText = err.Error()
		return nil
	}
	d.sending, d.errText = true, ""
	run := d.run
	ctx, seq := d.req.begin(requestTimeoutQuick)
	return func() tea.Msg {
		res, err := api.RunAction(ctx, ipc.RunActionParams{ID: run.ID, Kind: model.ActionSend, Text: text})
		return messageSentMsg{run: run, res: res, err: err, seq: seq}
	}
}

func (m *Model) handleMessageSent(msg messageSentMsg) (tea.Model, tea.Cmd) {
	dialog := m.sendMessage
	if dialog == nil || !dialog.req.finish(msg.seq) {
		return m, nil
	}
	dialog.sending = false
	if msg.err != nil {
		dialog.errText = msg.err.Error()
		if errors.Is(msg.err, context.DeadlineExceeded) {
			dialog.errText = "No answer in time. The message may have been sent; jump to check"
		}
		m.messages = m.messages.add(message{at: time.Now(), text: fmt.Sprintf("%s · %s", formatRunIssueBadge(msg.run), dialog.errText), isErr: true})
		return m, m.fetchSnapshotCmd()
	}
	m.sendMessage = nil
	m.setToast(formatRunIssueBadge(msg.run)+" · "+msg.res.Message, false)
	return m, m.fetchSnapshotCmd()
}

func (d *sendMessageModal) view(st styles, maxWidth int, maxHeight int, spinnerView string) string {
	boxWidth, innerWidth := resolveOverlayWidths(overlayWidthCompact, maxWidth)
	roomy := maxHeight >= overlayRoomyHeight
	rows, minBody := messageFieldRowsShort, messageFieldRowsShort+1
	if roomy {
		rows, minBody = messageFieldRows, messageFieldRows+2
	}
	d.input.SetHeight(rows)
	body := renderOverlayTextareaField(st, &d.input, innerWidth, !d.sending)
	if roomy {
		body = append(body, "")
	}

	var status []string
	primary, cancel, hint := " enter send ", " esc close ", "^J new line"
	switch {
	case d.sending:
		status = append(status, st.overlayAuto.Render(" "+spinnerView+" Sending..."))
		primary, cancel, hint = "", " esc stop waiting ", ""
	case d.errText != "":
		lines := wrapText("✗ "+d.errText, maxInt(10, innerWidth-2))
		if len(lines) > messageStatusRows {
			lines = lines[:messageStatusRows]
			lines[messageStatusRows-1] = truncateText(lines[messageStatusRows-1]+"…", innerWidth-2)
		}
		for _, line := range lines {
			status = append(status, st.overlayErr.Render(" "+line))
		}
	}
	return renderOverlayFrame(st, overlaySpec{
		title:        "message agent",
		subtitle:     joinHints(d.run.Project, formatRunIssueBadge(d.run), d.run.Harness),
		body:         body,
		statusLines:  status,
		hint:         hint,
		primaryLabel: primary,
		cancelLabel:  cancel,
		minBodyLines: minBody,
		boxWidth:     boxWidth,
		maxHeight:    maxHeight,
	})
}
