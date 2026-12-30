package tui

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

type pasteProgram struct {
	*Model
	left int
}

func (p *pasteProgram) Init() tea.Cmd { return nil }

func (p *pasteProgram) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	p.Model.Update(msg)
	if _, ok := msg.(tea.PasteMsg); ok {
		p.left--
	}
	if p.left == 0 {
		return p, tea.Quit
	}
	return p, nil
}

func pasteIntoProgram(t *testing.T, m *Model, pastes int, chunks ...string) {
	t.Helper()
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer out.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() {
		for _, chunk := range chunks {
			_, _ = out.WriteString(chunk)
			time.Sleep(time.Millisecond)
		}
	}()
	options := append(m.programOptions(in), tea.WithContext(ctx), tea.WithOutput(io.Discard), tea.WithWindowSize(100, 30), tea.WithoutSignalHandler())
	if _, err := tea.NewProgram(&pasteProgram{Model: m, left: pastes}, options...).Run(); err != nil {
		t.Fatal(err)
	}
}

func bracketed(text string) string { return "\x1b[200~" + text + "\x1b[201~" }

func TestTerminalPasteTheBoxCannotKeepIsRefused(t *testing.T) {
	for name, tc := range map[string]struct{ paste, want string }{
		"escape sequence":     {"red\x1b[31mtext", "control character U+001B"},
		"unfinished sequence": {"title\x1b]0;x", "control character U+001B"},
		"invalid UTF-8":       {"x\xffy", "not valid UTF-8"},
		"U+FFFD":              {"caf\uFFFD.txt", "use dispatch run send"},
	} {
		t.Run(name, func(t *testing.T) {
			m, acts := messageModel(t, 100, 30)
			sendKey(m, "w")
			pasteIntoProgram(t, m, 2, "typed "+bracketed(tc.paste)+bracketed(""))
			if view := viewText(m); !strings.Contains(view, tc.want) {
				t.Fatalf("not refused:\n%s", view)
			}
			pumpCmd(m, sendKey(m, "enter"))
			if len(acts.acted) != 1 || acts.acted[0].Text != "typed " {
				t.Fatalf("acted %+v", acts.acted)
			}
		})
	}
}

func TestTerminalPasteReachesTheAgentUnchanged(t *testing.T) {
	long := strings.Repeat("Привет, 世界 👩‍💻\n", 300)
	m, acts := messageModel(t, 100, 30)
	sendKey(m, "w")
	pasteIntoProgram(t, m, 3, "a"+bracketed("- one\r\n")+"b", "\x1b[20", "0~/two\x1b[2", "01~c", bracketed(long))
	pumpCmd(m, sendKey(m, "enter"))
	if want := "a- one\nb/twoc" + long; len(acts.acted) != 1 || acts.acted[0].Text != want {
		t.Fatalf("acted %+v", acts.acted)
	}
}

func TestTerminalPasteElsewhereDropsEscapeSequences(t *testing.T) {
	m, _ := messageModel(t, 100, 30)
	sendKey(m, ":")
	pasteIntoProgram(t, m, 1, bracketed("send\x1b[31m a\xff mess\uFFFDage"))
	sendKey(m, "enter")
	if m.sendMessage == nil {
		t.Fatalf("the palette did not find the command:\n%s", viewText(m))
	}
}
