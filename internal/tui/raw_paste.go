package tui

import (
	"bytes"
	"io"
	"os"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"
)

// Bubble Tea drops escape sequences, U+FFFD and invalid UTF-8 from a paste while it decodes it.
// rawPasteInput passes on empty pastes and keeps the real bytes, so the message box can refuse them.
type rawPasteInput struct {
	*os.File
	tail    []byte
	pasting bool
	paste   []byte

	mu     sync.Mutex
	pastes []string
}

func (in *rawPasteInput) Read(p []byte) (int, error) {
	room := len(p) - len(xansi.BracketedPasteEnd) + 1
	if room <= 0 {
		return 0, io.ErrShortBuffer
	}
	n, err := in.File.Read(p[:room])
	out := make([]byte, 0, len(p))
	for _, b := range p[:n] {
		if in.pasting {
			in.paste = append(in.paste, b)
			if text, ended := bytes.CutSuffix(in.paste, []byte(xansi.BracketedPasteEnd)); ended {
				in.keep(string(text))
				in.pasting, in.paste = false, nil
				out = append(out, xansi.BracketedPasteEnd...)
			}
			continue
		}
		out = append(out, b)
		in.tail = append(in.tail, b)
		if extra := len(in.tail) - len(xansi.BracketedPasteStart); extra > 0 {
			in.tail = in.tail[extra:]
		}
		if string(in.tail) == xansi.BracketedPasteStart {
			in.pasting, in.tail = true, nil
		}
	}
	return copy(p, out), err
}

func (in *rawPasteInput) keep(text string) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.pastes = append(in.pastes, text)
}

func (in *rawPasteInput) next() (string, bool) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if len(in.pastes) == 0 {
		return "", false
	}
	text := in.pastes[0]
	in.pastes = in.pastes[1:]
	return text, true
}

func (m *Model) programOptions(file *os.File) []tea.ProgramOption {
	in := &rawPasteInput{File: file}
	return []tea.ProgramOption{tea.WithInput(in), tea.WithFilter(func(_ tea.Model, msg tea.Msg) tea.Msg {
		if _, ok := msg.(tea.PasteMsg); !ok {
			return msg
		}
		text, ok := in.next()
		if !ok {
			return msg
		}
		if m.sendMessage == nil {
			text = strings.ReplaceAll(strings.ToValidUTF8(xansi.Strip(text), ""), "\uFFFD", "")
		}
		return tea.PasteMsg{Content: text}
	})}
}
