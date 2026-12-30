package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func idleRun(id string) model.Run {
	return model.Run{
		ID: id, Project: "alpha", Source: "linear", IssueID: "OFF-30", IssueTitle: "Quick note", Harness: "claude",
		AssignedHost: "local", RexSessionID: "session:" + id, RexBlockID: "block:" + id, Status: model.RunIdle, UpdatedAt: time.Now(),
		Actions: []model.RunAction{{Kind: model.ActionJump, Label: "jump", Pending: true, Since: time.Now()}},
	}
}

func messageModel(t *testing.T, width, height int) (*Model, *fakeActionState) {
	t.Helper()
	m, acts := inboxModel(t, width, height, idleRun("run-a"))
	selectAgentByID(t, m, "run-a")
	acts.result = ipc.RunActionResult{Message: "Sent, and the agent started working"}
	return m, acts
}

func TestMessageIsSentFromEveryPlace(t *testing.T) {
	places := map[string]func(m *Model){
		"agent list": func(m *Model) { sendKey(m, "w") },
		"agent info": func(m *Model) { sendKey(m, "i"); sendKey(m, "w") },
		"needs you":  func(m *Model) { sendKey(m, "tab"); sendKey(m, "w") },
		"palette": func(m *Model) {
			sendKey(m, ":")
			m.Update(tea.PasteMsg{Content: "send a message"})
			sendKey(m, "enter")
		},
	}
	for name, open := range places {
		t.Run(name, func(t *testing.T) {
			m, acts := messageModel(t, 100, 30)
			open(m)
			if view := viewText(m); m.sendMessage == nil || !strings.Contains(view, "message agent") || !strings.Contains(view, "^J new line") {
				t.Fatalf("no message box:\n%s", view)
			}
			m.Update(tea.PasteMsg{Content: "- one"})
			sendKey(m, "ctrl+j")
			m.Update(tea.PasteMsg{Content: "- two"})
			pumpCmd(m, sendKey(m, "enter"))
			if len(acts.acted) != 1 || acts.acted[0].Kind != model.ActionSend || acts.acted[0].ID != "run-a" || acts.acted[0].Text != "- one\n- two" {
				t.Fatalf("acted %+v", acts.acted)
			}
			if m.sendMessage != nil || !strings.Contains(m.toastText, "started working") {
				t.Fatalf("box %v, toast %q", m.sendMessage, m.toastText)
			}
		})
	}
}

func TestMessageKeyFollowsTheKeymap(t *testing.T) {
	m, _ := messageModel(t, 120, 30)
	if line := bottomLine(m); !strings.Contains(line, "message w") {
		t.Fatalf("bottom line %q", line)
	}
	useKeys(t, m, "[keys.main]\nw = \"no_op\"\nz = \"send_message\"\n")
	if line := bottomLine(m); !strings.Contains(line, "message z") {
		t.Fatalf("bottom line %q", line)
	}
	sendKey(m, "w")
	if m.sendMessage != nil {
		t.Fatal("w still opens the box")
	}
	sendKey(m, "z")
	if m.sendMessage == nil {
		t.Fatal("z does not open the box")
	}
}

func TestMessageIsRefusedWithAReason(t *testing.T) {
	cases := map[string]struct {
		change func(*model.Run)
		want   string
	}{
		"reason from the daemon": {func(r *model.Run) { r.SendRefusal = "approve, deny or jump to it first" }, "approve, deny or jump"},
		"older server":           {func(r *model.Run) { r.Status = model.RunBlocked }, "it needs you first"},
		"starting":               {func(r *model.Run) { r.Status = model.RunProvisioning }, "still starting"},
		"disconnected":           {func(r *model.Run) { r.Status = model.RunDisconnected }, "not answering"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			run := idleRun("run-a")
			tc.change(&run)
			m, acts := inboxModel(t, 120, 30, run)
			selectAgentByID(t, m, "run-a")
			if line := bottomLine(m); strings.Contains(line, "message w") {
				t.Fatalf("offered on the bottom line: %q", line)
			}
			sendKey(m, "w")
			if m.sendMessage != nil || !m.toastErr || !strings.Contains(m.toastText, tc.want) || len(acts.acted) != 0 {
				t.Fatalf("box %v, toast %q", m.sendMessage, m.toastText)
			}
		})
	}
}

func TestFailedMessageKeepsTheText(t *testing.T) {
	m, acts := messageModel(t, 60, 14)
	acts.err = errors.New("cannot message the agent: approve, deny or jump to it first. Nothing was sent")
	sendKey(m, "w")
	pumpCmd(m, sendKey(m, "enter"))
	if !strings.Contains(viewText(m), "the message is empty") || len(acts.acted) != 0 {
		t.Fatalf("an empty message was not refused:\n%s", viewText(m))
	}
	m.Update(tea.PasteMsg{Content: "keep me"})
	pumpCmd(m, sendKey(m, "enter"))
	m.Update(struct{}{})
	if view := viewText(m); !strings.Contains(view, "keep me") || !strings.Contains(view, "Nothing was sent") || !strings.Contains(view, "esc close") {
		t.Fatalf("text or reason lost:\n%s", view)
	}
	if last := m.messages[len(m.messages)-1]; !last.isErr || strings.Contains(last.text, "keep me") {
		t.Fatalf("message log %+v", last)
	}
	acts.err = context.DeadlineExceeded
	pumpCmd(m, sendKey(m, "enter"))
	if view := viewText(m); !strings.Contains(view, "may have been sent") || !strings.Contains(view, "keep me") {
		t.Fatalf("view:\n%s", view)
	}
	sendKey(m, "esc")
	if m.sendMessage != nil {
		t.Fatal("esc did not close the box")
	}
}

func TestEscapeStopsWaitingForASlowSend(t *testing.T) {
	m, acts := messageModel(t, 80, 24)
	sendKey(m, "w")
	m.Update(tea.PasteMsg{Content: "slow"})
	cmd := sendKey(m, "enter")
	if view := viewText(m); !strings.Contains(view, "Sending...") || !strings.Contains(view, "esc stop waiting") {
		t.Fatalf("view:\n%s", view)
	}
	if again := sendKey(m, "enter"); again != nil {
		t.Fatal("a second enter sent it twice")
	}
	sendKey(m, "esc")
	if view := viewText(m); !strings.Contains(view, "may have been sent") || !strings.Contains(view, "slow") {
		t.Fatalf("view:\n%s", view)
	}
	pumpCmd(m, cmd)
	if m.sendMessage == nil || len(acts.acted) != 1 {
		t.Fatal("a late answer closed the box")
	}
}

func TestPastedMessageKeepsItsLines(t *testing.T) {
	m, acts := messageModel(t, 80, 24)
	sendKey(m, "w")
	m.Update(tea.PasteMsg{Content: "one\r\ntwo"})
	pumpCmd(m, sendKey(m, "enter"))
	if len(acts.acted) != 1 || acts.acted[0].Text != "one\ntwo" {
		t.Fatalf("acted %+v", acts.acted)
	}
}

func TestPasteTheBoxCannotKeepIsRefused(t *testing.T) {
	for paste, want := range map[string]string{
		"a\tb\x1b[31mc": "control character U+001B",
		"broken \xff":   "not valid UTF-8",
		"caf\uFFFD.txt": "use dispatch run send",
	} {
		t.Run(want, func(t *testing.T) {
			m, acts := messageModel(t, 100, 30)
			sendKey(m, "w")
			m.Update(tea.PasteMsg{Content: "typed "})
			m.Update(tea.PasteMsg{Content: paste})
			if view := viewText(m); !strings.Contains(view, want) || !strings.Contains(view, "typed") {
				t.Fatalf("text or reason lost:\n%s", view)
			}
			m.Update(tea.PasteMsg{Content: "one\r\n\ttwo\rthree"})
			if view := viewText(m); strings.Contains(view, want) {
				t.Fatalf("the reason stayed after a good paste:\n%s", view)
			}
			pumpCmd(m, sendKey(m, "enter"))
			if len(acts.acted) != 1 || acts.acted[0].Text != "typed one\n    two\nthree" {
				t.Fatalf("acted %+v", acts.acted)
			}
		})
	}
}

func TestMessageBoxNeverReadsTheClipboardItself(t *testing.T) {
	m, _ := messageModel(t, 80, 24)
	sendKey(m, "w")
	if cmd := m.updateSendMessage(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl}); cmd != nil {
		t.Fatal("ctrl+v starts a paste that skips the check")
	}
}
