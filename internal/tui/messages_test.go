package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Kareeme246/dispatch/internal/model"
)

func captureCopies(m *Model) *[]string {
	copied := &[]string{}
	m.copyText = func(text string) tea.Cmd {
		*copied = append(*copied, text)
		return func() tea.Msg { return copiedMsg{} }
	}
	return copied
}

func TestMessageLogOutlivesTheToast(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	copied := captureCopies(m)
	long := "dispatch failed: daemon rejected request: " + strings.Repeat("harness conflicts with effort ", 12) + "END"
	m.setToast("Added project dispatch", false)
	m.setToast(long, true)
	if view := viewText(m); !strings.Contains(view, "m details") {
		t.Fatalf("an error toast does not say how to read it:\n%s", view)
	}
	m.showToast("", false)
	sendKey(m, "m")
	if view := viewText(m); !strings.Contains(view, "END") || !strings.Contains(view, "Added project dispatch") {
		t.Fatalf("log does not show the whole message:\n%s", view)
	}
	pumpCmd(m, sendKey(m, "y"))
	if len(*copied) != 1 || (*copied)[0] != long {
		t.Fatalf("copied %q", *copied)
	}
	if m.toastText != "Copied" || len(m.messages) != 2 {
		t.Fatalf("toast %q, %d messages", m.toastText, len(m.messages))
	}
	sendKey(m, "j")
	pumpCmd(m, sendKey(m, "y"))
	if len(*copied) != 2 || (*copied)[1] != "Added project dispatch" {
		t.Fatalf("copied %q", *copied)
	}
	sendKey(m, "c")
	if view := viewText(m); len(m.messages) != 2 || !strings.Contains(view, "press c again") {
		t.Fatalf("first c must ask before clearing the log:\n%s", view)
	}
	sendKey(m, "c")
	if view := viewText(m); len(m.messages) != 0 || !strings.Contains(view, "No messages") {
		t.Fatalf("second c did not clear the log:\n%s", view)
	}
	sendKey(m, "esc")
	if m.messagesOverlay != nil {
		t.Fatal("esc did not close the log")
	}
}

func TestMessageLogKeepsTheLastFifty(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	for i := range 60 {
		m.setToast(fmt.Sprintf("message %d", i), false)
	}
	if len(m.messages) != messageLogSize || m.messages[0].text != "message 10" {
		t.Fatalf("%d messages, first %q", len(m.messages), m.messages[0].text)
	}
	sendKey(m, "m")
	for range 60 {
		sendKey(m, "j")
	}
	if view := viewText(m); !strings.Contains(view, "▸ ✓") || !strings.Contains(view, "message 10") {
		t.Fatalf("the oldest message cannot be reached:\n%s", view)
	}
}

func TestShortInfoToastHasNoDetailsHint(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 160
	m.setToast("Copied", false)
	if view := viewText(m); strings.Contains(view, "m details") {
		t.Fatalf("a short toast offers details:\n%s", view)
	}
}

func TestRunErrorIsLastAndCopies(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	copied := captureCopies(m)
	finished := time.Now().Add(-time.Minute)
	run := model.Run{
		ID: "run-err", Project: "alpha", Source: "linear", IssueID: "OFF-17", IssueTitle: "Clean up", Task: model.TaskDesign, Harness: "agy",
		Status: model.RunFailed, StatusMsg: "harness exited with status 1", ErrorMsg: "error: invalid model selection", Branch: "dispatch/off-17", FinishedAt: &finished,
	}
	m.openRunDetail(run, "")
	view := viewText(m)
	header, body, _ := strings.Cut(view, "◆ EXECUTION")
	if !strings.Contains(header, "harness exited with status 1 · error below ↓") || strings.Contains(header, "▲ ERROR") {
		t.Fatalf("header does not point at the error:\n%s", view)
	}
	if strings.Index(body, "▲ ERROR") < strings.Index(body, "Debug details") {
		t.Fatalf("error is not last:\n%s", view)
	}
	pumpCmd(m, sendKey(m, "y"))
	if len(*copied) != 1 || (*copied)[0] != "error: invalid model selection\nStatus: harness exited with status 1" {
		t.Fatalf("copied %q", *copied)
	}
	sendKey(m, "m")
	if m.messagesOverlay == nil {
		t.Fatal("m does not open the log from run detail")
	}
}

func TestRunDetailSendsPermissionsToTheInbox(t *testing.T) {
	run := permissionRun("run-a", "OFF-21", testPrompt, "h1", time.Minute)
	m, acts := inboxModel(t, 160, 45, boardRun("run-b", time.Hour), run)
	m.openRunDetail(run, "")
	if view := viewText(m); !strings.Contains(view, "◆ ACTIONS") || !strings.Contains(view, "read and answer the permission prompt") {
		t.Fatalf("no actions section:\n%s", view)
	}
	pumpCmd(m, sendKey(m, "enter"))
	if m.runDetail != nil || !m.inboxFocused() || m.inbox.runID != "run-a" || len(acts.acted) != 0 {
		t.Fatalf("enter did not open the card: focused=%v run=%s", m.inboxFocused(), m.inbox.runID)
	}
}
