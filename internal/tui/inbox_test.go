package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

const testPrompt = "Bash command\nRun the TUI test suite\n\ngo test ./internal/tui/...\n\nDo you want to proceed?"

func permissionRun(id, issue, prompt, hash string, waited time.Duration) model.Run {
	since := time.Now().Add(-waited)
	started := since.Add(-time.Hour)
	return model.Run{
		ID: id, Project: "alpha", Source: "linear", IssueID: issue, IssueTitle: "Agent info view polish", Harness: "claude", Model: "opus",
		AssignedHost: "mac-studio", RexSessionID: "session:" + id, RexBlockID: "block:" + id, Status: model.RunBlocked,
		StatusMsg: "approve Bash: go test ./internal/tui/...", BlockedOn: model.BlockedOnPermission, StartedAt: &started, UpdatedAt: since,
		Actions: []model.RunAction{
			{Kind: model.ActionApprove, Label: "approve", Pending: true, Since: since, Prompt: prompt, PromptHash: hash},
			{Kind: model.ActionDeny, Label: "deny", Pending: true, Since: since, PromptHash: hash},
			{Kind: model.ActionJump, Label: "jump", Pending: true, Since: since},
		},
	}
}

func boardRun(id string, waited time.Duration) model.Run {
	since := time.Now().Add(-waited)
	return model.Run{
		ID: id, Project: "alpha", Source: "linear", IssueID: "OFF-17", IssueTitle: "Clean up dispatch ui text", Harness: "agy",
		AssignedHost: "local", RexSessionID: "session:" + id, RexBlockID: "block:" + id, Status: model.RunWorking, UpdatedAt: since,
		Actions: []model.RunAction{{Kind: model.ActionOpenBoard, Label: "open board", Pending: true, Since: since, URL: "http://127.0.0.1:4387/session/a"}},
	}
}

func inboxModel(t *testing.T, width, height int, runs ...model.Run) (*Model, *fakeActionState) {
	t.Helper()
	m, daemon, _, _ := newTestHarnessModel(t)
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	m.activePane, m.mainTab = paneMain, tabAgents
	pushRuns(m, runs...)
	m.inbox.changedAt = time.Time{}
	return m, daemon.actions()
}

func pushRuns(m *Model, runs ...model.Run) {
	m.Update(snapshotLoadedMsg{snapshot: ipc.StateSnapshot{Runs: runs}})
}

func TestInboxShowsTheFullPromptBesideTheList(t *testing.T) {
	m, _ := inboxModel(t, 160, 45, permissionRun("run-a", "OFF-21", testPrompt, "h1", 3*time.Minute), boardRun("run-b", 12*time.Minute))
	view := viewText(m)
	for _, want := range []string{"NEEDS YOU 2", "◆ OFF-17 · Lavish review", "◆ OFF-21 · permission", "go test ./internal/tui/...", "NEEDS YOU 2  answer  tab", "12m", "3m"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q:\n%s", want, view)
		}
	}
	sendKey(m, "tab")
	if view := viewText(m); !m.inboxFocused() || !strings.Contains(view, "open board  ↵") {
		t.Fatalf("tab did not focus the inbox:\n%s", view)
	}
	sendKey(m, "2")
	if m.inbox.index != 0 {
		t.Fatal("a digit still selects a card")
	}
	sendKey(m, "j")
	if view := viewText(m); !strings.Contains(view, "approve  a   deny  n   jump  b") {
		t.Fatalf("j did not select the permission card:\n%s", view)
	}
	sendKey(m, "tab")
	if m.inboxFocused() {
		t.Fatal("tab did not return to the list")
	}
}

func TestInboxCollapsesToABadgeOnNarrowTerminals(t *testing.T) {
	m, _ := inboxModel(t, 100, 24, permissionRun("run-a", "OFF-21", testPrompt, "h1", 3*time.Minute))
	view := viewText(m)
	if !strings.Contains(view, "● 1 needs you") || strings.Contains(view, "┌") {
		t.Fatalf("expected only a badge:\n%s", view)
	}
	sendKey(m, "!")
	if view := viewText(m); !strings.Contains(view, "go test ./internal/tui/...") || !strings.Contains(view, "approve  a") {
		t.Fatalf("! did not open the inbox:\n%s", view)
	}
}

func TestInboxKeysFromOtherTabs(t *testing.T) {
	m, _ := inboxModel(t, 160, 45, permissionRun("run-a", "OFF-21", testPrompt, "h1", time.Minute))
	sendKey(m, "e")
	if view := viewText(m); !strings.Contains(view, "agents 1 · ! 1") {
		t.Fatalf("no badge on another tab:\n%s", view)
	}
	sendKey(m, "!")
	if !m.isAgentsTab() || !m.inboxFocused() {
		t.Fatal("! did not jump to the inbox")
	}
}

func TestApproveSendsTheHashOnScreen(t *testing.T) {
	m, acts := inboxModel(t, 160, 45, permissionRun("run-a", "OFF-21", testPrompt, "h1", time.Minute))
	acts.result = ipc.RunActionResult{Message: "Approved the permission prompt"}
	sendKey(m, "a")
	if len(acts.acted) != 0 {
		t.Fatal("a answered a prompt while the list had focus")
	}
	sendKey(m, "tab")
	cmd := sendKey(m, "a")
	if again := sendKey(m, "a"); again != nil {
		t.Fatal("a second press sent the answer twice")
	}
	pumpCmd(m, cmd)
	if len(acts.acted) != 1 || acts.acted[0].Kind != model.ActionApprove || acts.acted[0].PromptHash != "h1" || acts.acted[0].ID != "run-a" {
		t.Fatalf("acted %+v", acts.acted)
	}
	if !strings.Contains(m.toastText, "OFF-21 · Approved") {
		t.Fatalf("toast %q", m.toastText)
	}
	acts.err = errors.New("the permission prompt changed since you saw it")
	pumpCmd(m, sendKey(m, "n"))
	if len(acts.acted) != 2 || acts.acted[1].Kind != model.ActionDeny || !m.toastErr {
		t.Fatalf("acted %+v toast %q", acts.acted, m.toastText)
	}
}

func TestApproveIgnoresAPromptThatJustReplacedAnother(t *testing.T) {
	m, acts := inboxModel(t, 160, 45, permissionRun("run-a", "OFF-21", testPrompt, "h1", time.Minute))
	sendKey(m, "tab")
	pushRuns(m, permissionRun("run-a", "OFF-21", "Bash command\n\nrm -rf /\n\nDo you want to proceed?", "h2", time.Second))
	for _, key := range []string{"a", "n"} {
		pumpCmd(m, sendKey(m, key))
	}
	if len(acts.acted) != 0 {
		t.Fatalf("answered a prompt the user had no time to read: %+v", acts.acted)
	}
	m.inbox.changedAt = time.Now().Add(-inboxSettleTime)
	pumpCmd(m, sendKey(m, "a"))
	if len(acts.acted) != 1 || acts.acted[0].PromptHash != "h2" {
		t.Fatalf("acted %+v", acts.acted)
	}
}

func TestApproveNeedsTheWholePromptRead(t *testing.T) {
	var b strings.Builder
	for i := range 60 {
		fmt.Fprintf(&b, "touch file-%d.txt && \\\n", i)
	}
	m, acts := inboxModel(t, 160, 45, permissionRun("run-a", "OFF-21", b.String()+"rm -rf ./last", "h1", time.Minute))
	sendKey(m, "tab")
	pumpCmd(m, sendKey(m, "a"))
	if len(acts.acted) != 0 || !strings.Contains(m.toastText, "Read the whole prompt") {
		t.Fatalf("approved an unread prompt, toast %q", m.toastText)
	}
	for range 60 {
		sendKey(m, "J")
	}
	if view := viewText(m); !strings.Contains(view, "rm -rf ./last") {
		t.Fatalf("cannot scroll to the end:\n%s", view)
	}
	pumpCmd(m, sendKey(m, "a"))
	if len(acts.acted) != 1 {
		t.Fatal("approve did nothing after the prompt was read")
	}
}

func TestSelectionFollowsTheRunWhenGroupsChange(t *testing.T) {
	first, second := boardRun("run-a", time.Minute), boardRun("run-b", time.Hour)
	first.Actions, second.Actions = nil, nil
	m, _ := inboxModel(t, 160, 45, first, second)
	selectAgentByID(t, m, "run-a")
	second.Status = model.RunBlocked
	pushRuns(m, first, second)
	if run, _ := m.selectedRun(); run.ID != "run-a" {
		t.Fatalf("selection jumped to %s", run.ID)
	}
}

func TestOpenBoardOpensTheReturnedURL(t *testing.T) {
	m, acts := inboxModel(t, 160, 45, boardRun("run-b", time.Minute))
	acts.result = ipc.RunActionResult{Message: "Board is ready", URL: "http://127.0.0.1:5001/session/a"}
	sendKey(m, "tab")
	pumpCmd(m, sendKey(m, "enter"))
	if len(acts.acted) != 1 || acts.acted[0].Kind != model.ActionOpenBoard {
		t.Fatalf("acted %+v", acts.acted)
	}
}

func TestDoneAndFailedRunsStayForADay(t *testing.T) {
	recent, old := time.Now().Add(-3*time.Hour), time.Now().Add(-30*time.Hour)
	runs := []model.Run{
		{ID: "ok", Status: model.RunFinished, FinishedAt: &recent},
		{ID: "old", Status: model.RunFinished, FinishedAt: &old},
		{ID: "cancelled", Status: model.RunCancelled, FinishedAt: &recent},
		{ID: "failed-kept", Status: model.RunFailed, FinishedAt: &recent, WorktreePath: "/tmp/wt"},
		{ID: "failed-gone", Status: model.RunFailed, FinishedAt: &recent},
	}
	groups := groupRuns(runs, time.Now())
	ids := func(g agentGroup) string {
		var out []string
		for _, r := range groups[g] {
			out = append(out, r.ID)
		}
		return strings.Join(out, " ")
	}
	if ids(groupDone) != "ok" || ids(groupFailed) != "failed-gone" || ids(groupNeedsYou) != "failed-kept" {
		t.Fatalf("done %q, failed %q, needs you %q", ids(groupDone), ids(groupFailed), ids(groupNeedsYou))
	}
}

func TestPanesFitEveryWidth(t *testing.T) {
	long := permissionRun("run-a", "OFF-21", strings.Repeat("abcdefghij ", 40), "h1", time.Minute)
	long.IssueTitle = strings.Repeat("long title ", 20)
	for _, width := range []int{80, 100, 109, 110, 120, 160, 220} {
		for _, focus := range []bool{false, true} {
			m, _ := inboxModel(t, width, 24, long, boardRun("run-b", time.Hour))
			if focus {
				sendKey(m, "tab")
			}
			lines := strings.Split(viewText(m), "\n")
			if len(lines) != 24 {
				t.Fatalf("width %d focus %v: %d lines", width, focus, len(lines))
			}
			for _, line := range lines {
				if w := len([]rune(line)); w > width {
					t.Fatalf("width %d focus %v: line is %d wide: %q", width, focus, w, line)
				}
			}
		}
	}
}

func TestWrapVerbatimKeepsEveryCharacter(t *testing.T) {
	text := "go test ./internal/tui/... && touch lab-approved.txt\n    indented   gaps\n" + strings.Repeat("x", 95) + "\n界界界界界 end"
	for width := 1; width <= 60; width++ {
		lines := wrapVerbatim(text, width)
		if got, want := strings.Join(lines, ""), strings.ReplaceAll(text, "\n", ""); got != want {
			t.Fatalf("width %d changed the text: %q", width, got)
		}
		for _, line := range lines {
			if w := lipgloss.Width(line); w > maxInt(width, 2) {
				t.Fatalf("width %d: line is %d wide: %q", width, w, line)
			}
		}
	}
	if lines := wrapVerbatim("touch lab-approved.txt", 12); lines[0] != "touch " {
		t.Fatalf("split a word that fits on its own line: %q", lines)
	}
}
