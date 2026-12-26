package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

const (
	messageLogSize   = 50
	clipboardTimeout = 3 * time.Second
)

type message struct {
	at    time.Time
	text  string
	cli   string
	isErr bool
}

func (e message) copyText() string {
	if e.cli == "" {
		return e.text
	}
	return e.text + "\n" + e.cli
}

type messageLog []message

func (l messageLog) add(e message) messageLog {
	l = append(l, e)
	if len(l) > messageLogSize {
		l = append(messageLog(nil), l[len(l)-messageLogSize:]...)
	}
	return l
}

func (m *Model) setToast(text string, isErr bool) {
	m.showToast(text, isErr)
	if strings.TrimSpace(text) != "" {
		m.messages = m.messages.add(message{at: time.Now(), text: text, isErr: isErr})
		if m.messagesOverlay != nil && m.messagesOverlay.cursor > 0 {
			m.messagesOverlay.cursor = minInt(m.messagesOverlay.cursor+1, len(m.messages)-1)
		}
	}
}

func (m *Model) showToast(text string, isErr bool) {
	m.toastText = text
	m.toastErr = isErr
	m.toastCLI = ""
	if text == "" {
		m.toastExpiresAt = time.Time{}
		return
	}
	d := toastDurationInfo
	if isErr {
		d = toastDurationErr
	}
	m.toastExpiresAt = time.Now().Add(d)
}

func (m *Model) setToastCLI(cli string) {
	m.toastCLI = cli
	if n := len(m.messages); n > 0 {
		m.messages[n-1].cli = cli
	}
}

type copiedMsg struct {
	err error
}

func onLocalMac() bool {
	return runtime.GOOS == "darwin" && os.Getenv("SSH_CONNECTION") == "" && os.Getenv("SSH_TTY") == ""
}

func copyToClipboardCmd(text string) tea.Cmd {
	return tea.Batch(tea.SetClipboard(text), func() tea.Msg {
		if !onLocalMac() {
			return copiedMsg{}
		}
		ctx, cancel := context.WithTimeout(context.Background(), clipboardTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, "pbcopy")
		cmd.Stdin = strings.NewReader(text)
		return copiedMsg{err: cmd.Run()}
	})
}

func (m *Model) handleCopiedMsg(msg copiedMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.showToast(fmt.Sprintf("Copied through the terminal only, pbcopy failed: %v", msg.err), true)
		return m, nil
	}
	m.showToast("Copied", false)
	return m, nil
}

type messagesOverlay struct {
	cursor       int
	scroll       int
	confirmClear bool
}

func (m *Model) openMessages() {
	m.messagesOverlay = &messagesOverlay{}
}

func (m *Model) messageAt(cursor int) (message, bool) {
	i := len(m.messages) - 1 - cursor
	if i < 0 || i >= len(m.messages) {
		return message{}, false
	}
	return m.messages[i], true
}

func (m *Model) messagesOverlayPageRows() int {
	return maxInt(4, minInt(20, m.computeLayout().height-9))
}

func (m *Model) updateMessagesOverlay(msg tea.Msg) (tea.Model, tea.Cmd) {
	press, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	o := m.messagesOverlay
	key := press.String()
	if key != "c" {
		o.confirmClear = false
	}
	switch key {
	case "esc", "q", "m":
		m.messagesOverlay = nil
	case "J":
		o.scroll++
	case "K":
		o.scroll = maxInt(0, o.scroll-1)
	case "pgdown":
		o.scroll += m.messagesOverlayPageRows()
	case "pgup":
		o.scroll = maxInt(0, o.scroll-m.messagesOverlayPageRows())
	case "c":
		if len(m.messages) == 0 {
			return m, nil
		}
		if !o.confirmClear {
			o.confirmClear = true
			return m, nil
		}
		m.messages = nil
		m.showToast("", false)
		o.cursor, o.scroll, o.confirmClear = 0, 0, false
	case "y":
		if entry, ok := m.messageAt(o.cursor); ok {
			return m, m.copyText(entry.copyText())
		}
	default:
		before := o.cursor
		handleListNavKey(key, &o.cursor, len(m.messages))
		o.cursor = maxInt(0, o.cursor)
		if o.cursor != before {
			o.scroll = 0
		}
	}
	return m, nil
}

func (m *Model) renderMessagesOverlay(maxWidth, maxHeight int) string {
	st := m.styles
	o := m.messagesOverlay
	boxWidth, inner := resolveOverlayWidths(overlayWidthWide, maxWidth)
	rows := maxInt(4, minInt(20, maxHeight-9))

	var body []string
	start, end := 0, 0
	for cursor := range m.messages {
		entry, _ := m.messageAt(cursor)
		glyph, style := "✓", st.overlayDone
		if entry.isErr {
			glyph, style = "✗", st.overlayErr
		}
		stamp := entry.at.Format("15:04")
		textW := maxInt(8, inner-12)
		if cursor != o.cursor {
			body = append(body, st.overlayLine.Render("   ")+style.Render(glyph)+st.overlayMuted.Render(" "+stamp+" ")+st.overlayLine.Render(truncateText(entry.text, textW)))
			continue
		}
		start = len(body)
		for i, line := range wrapText(entry.copyText(), textW) {
			if i == 0 {
				body = append(body, st.overlayAuto.Render(" ▸ ")+style.Render(glyph)+st.overlayMuted.Render(" "+stamp+" ")+st.overlayTitle.Render(line))
				continue
			}
			body = append(body, st.overlayLine.Render(strings.Repeat(" ", 11)+line))
		}
		end = len(body)
	}
	if len(body) == 0 {
		body = []string{st.overlayMuted.Render(" No messages in this session yet")}
	}
	maxScroll := maxInt(0, end-start-rows)
	o.scroll = minInt(o.scroll, maxScroll)
	offset := start + o.scroll
	if end-start <= rows {
		offset = maxInt(0, minInt(start-rows/2, len(body)-rows))
		offset = maxInt(offset, end-rows)
	}
	body = body[offset:minInt(len(body), offset+rows)]

	hint := "esc close"
	switch {
	case len(m.messages) == 0:
		hint = "esc close"
	case o.confirmClear:
		hint = "press c again to clear · esc cancel"
	default:
		hint = "y copy · j/k move · c clear · esc close"
		if maxScroll > 0 {
			hint = "y copy · j/k move · J/K scroll · c clear · esc close"
		}
	}
	var status []string
	if m.toastText != "" && !m.toastExpiresAt.IsZero() && m.messagesOverlayToast() {
		status = []string{st.overlayDone.Render(" " + truncateText(m.toastText, inner-2))}
	}
	return renderOverlayFrame(st, overlaySpec{
		title:        "messages",
		subtitle:     "this session",
		body:         body,
		statusLines:  status,
		hint:         hint,
		minBodyLines: rows,
		boxWidth:     boxWidth,
		maxHeight:    maxHeight,
	})
}

func (m *Model) messagesOverlayToast() bool {
	last := len(m.messages) - 1
	return last < 0 || m.messages[last].text != m.toastText
}
