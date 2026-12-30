package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Kareeme246/dispatch/internal/model"
)

func bottomLine(m *Model) string {
	lines := strings.Split(viewText(m), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func useKeys(t *testing.T, m *Model, text string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keys.toml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, warnings := loadKeyMap(path)
	if len(warnings) != 0 {
		t.Fatalf("keys.toml warnings: %v", warnings)
	}
	m.keys = keys
}

func TestCapsStandBeforeTheirLabels(t *testing.T) {
	m, _ := paletteModel(t, 160, 42)
	view := viewText(m)
	for _, want := range []string{"tabs q/e", "+ add project  ⇧A", "+ add host  n", "+ new agent  c", "NEEDS YOU 1  answer  tab"} {
		if !strings.Contains(view, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(view, "to answer") {
		t.Error("the card still tells how to answer")
	}
	if t.Failed() {
		t.Log(view)
	}
	m.activePane = paneProjects
	if strings.Contains(viewText(m), "q/e") {
		t.Error("q/e does not switch tabs from the sidebar but is shown there")
	}
}

func TestBottomLineFollowsTheSelection(t *testing.T) {
	m, _ := paletteModel(t, 120, 34)
	const fixed = "settings , · keys ? · commands ^P"
	check := func(name, selection string) {
		t.Helper()
		if line := bottomLine(m); !strings.HasPrefix(line, selection) || !strings.HasSuffix(line, fixed) {
			t.Errorf("%s: %q, want %q and %q", name, line, selection, fixed)
		}
	}
	selectAgentByID(t, m, "run-work")
	check("working run", "jump enter · message w · suspend s · close x · details i")
	selectAgentByID(t, m, "run-board")
	check("waiting run", "answer enter · ")
	m.activePane, m.projectCursor = paneProjects, 2
	check("project", "open enter · details i")
	m.projectCursor = 1
	check("overview", "overview enter")
	m.projectCursor = 0
	check("add project", "add project enter")

	issue, _, _, _ := newTestHarnessModel(t)
	issue.width, issue.height = 120, 34
	issue.activePane, issue.mainTab = paneMain, tabIssues
	m = issue
	check("issue", "dispatch enter · select space · read ⇧I")
}

func TestKeysFollowKeysTomlAndUnboundKeysVanish(t *testing.T) {
	m, _ := paletteModel(t, 160, 42)
	selectAgentByID(t, m, "run-work")
	useKeys(t, m, "[keys.main]\ns = \"no_op\"\nz = \"suspend\"\n\"ctrl+p\" = \"no_op\"\n\":\" = \"no_op\"\nA = \"no_op\"\n")
	view := viewText(m)
	for _, want := range []string{"suspend z", "+ add project"} {
		if !strings.Contains(view, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, gone := range []string{"suspend s", "commands", "⇧A"} {
		if strings.Contains(strings.ReplaceAll(view, "suspend z", ""), gone) {
			t.Errorf("%q is shown without a key", gone)
		}
	}
	if t.Failed() {
		t.Log(view)
	}
	sendKey(m, "ctrl+p")
	if m.palette != nil {
		t.Error("ctrl+p still opens the palette")
	}
}

func TestDigitsDoNothingOutsideTextFields(t *testing.T) {
	press := func(name string, m *Model) {
		t.Helper()
		before := viewText(m)
		for _, digit := range "123456789" {
			if cmd := sendKey(m, string(digit)); cmd != nil {
				t.Errorf("%s: %c returned a command", name, digit)
			}
		}
		if after := viewText(m); after != before {
			t.Errorf("%s: digits changed the screen from\n%s\nto\n%s", name, before, after)
		}
	}
	for _, tab := range []mainTab{tabAgents, tabIssues, tabHistory} {
		m, _, _, _ := newTestHarnessModel(t)
		m.activePane, m.mainTab = paneMain, tab
		m.Update(tea.WindowSizeMsg{Width: 160, Height: 42})
		press("tab", m)
	}
	m, _ := inboxModel(t, 160, 42, boardRun("run-b", 2*time.Minute), permissionRun("run-a", "OFF-21", testPrompt, "h1", time.Minute))
	sendKey(m, "tab")
	press("needs you", m)
	sendKey(m, "i")
	press("run detail", m)
	sendKey(m, "esc")
	sendKey(m, "?")
	press("help", m)
	sendKey(m, "esc")

	m, _, _, _ = newTestHarnessModel(t)
	m.width, m.height = 120, 40
	sendKey(m, "P")
	press("prune", m)
	m.pruneModal = nil
	sendKey(m, ",")
	for _, tab := range []settingsTab{settingsTabProject, settingsTabHarnesses, settingsTabTools, settingsTabConnectors, settingsTabWorkflow, settingsTabAbout} {
		m.settingsModal.tab = tab
		press("settings", m)
	}
	m.settingsModal = nil
	m.closeConfirm = newCloseConfirmModal(m.runs[0], "uncommitted changes")
	press("close", m)
	m.closeConfirm = nil
	m.onboardingModal = m.newOnboarding()
	for step := onboardStepTools; step <= onboardStepProject; step++ {
		m.onboardingModal.step = step
		press("onboarding", m)
	}
	m.onboardingModal = nil

	m.activePane, m.mainTab, m.issueCursor = paneMain, tabIssues, 0
	m.openDispatchWizardForIssue(m.issues[0])
	for i, step := range m.wizard.steps {
		if step == stepContext {
			continue
		}
		m.wizard.stepIdx = i
		m.wizard.syncCursorForCurrentStep()
		press("dispatch step", m)
	}
}

func TestEnterOnAWaitingRunOpensItsCard(t *testing.T) {
	for _, width := range []int{100, 160} {
		m, acts := inboxModel(t, width, 42, boardRun("run-b", 9*time.Minute), permissionRun("run-a", "OFF-21", testPrompt, "h1", time.Minute))
		selectAgentByID(t, m, "run-a")
		pumpCmd(m, sendKey(m, "enter"))
		if !m.inboxFocused() || m.inbox.runID != "run-a" || len(acts.acted) != 0 {
			t.Fatalf("%d: focused=%v card=%s acted=%v", width, m.inboxFocused(), m.inbox.runID, acts.acted)
		}
		if view := viewText(m); !strings.Contains(view, "NEEDS YOU 2  back  esc") || !strings.Contains(view, "approve  a   deny  n") {
			t.Fatalf("%d: the card has no keys:\n%s", width, view)
		}
		sendKey(m, "k")
		if m.inbox.runID != "run-b" {
			t.Fatalf("%d: k stayed on %s", width, m.inbox.runID)
		}
		sendKey(m, "esc")
		if run, ok := m.selectedRun(); m.inboxFocused() || !ok || run.ID != "run-b" {
			t.Fatalf("%d: esc did not go back to the row of the card", width)
		}
	}
}

func TestHeldEnterDoesNotRunTheCardAction(t *testing.T) {
	m, acts := inboxModel(t, 160, 42, boardRun("run-b", 9*time.Minute))
	selectAgentByID(t, m, "run-b")
	sendKey(m, "enter")
	for range 5 {
		pumpCmd(m, sendKey(m, "enter"))
	}
	m.held.at = time.Now().Add(-time.Hour)
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true})
	pumpCmd(m, cmd)
	if len(acts.acted) != 0 {
		t.Fatalf("a held enter ran %v", acts.acted)
	}
	m.held.at = time.Now().Add(-time.Hour)
	pumpCmd(m, sendKey(m, "enter"))
	if len(acts.acted) != 1 || acts.acted[0].Kind != model.ActionOpenBoard {
		t.Fatalf("a new enter did not open the board: %v", acts.acted)
	}
}

func TestCloseDialogKeepsItsChoicesInShortTerminals(t *testing.T) {
	for height, wants := range map[int][]string{
		14: {"save to a branch b · suspend s", "↵ close & discard", "esc cancel"},
		24: {"Save progress to a git branch and close  b", "Suspend and keep the worktree  s"},
	} {
		m, _ := paletteModel(t, 60, height)
		m.closeConfirm = newCloseConfirmModal(m.runs[1], "1 unpushed commit(s)")
		m.closeConfirm.canSave, m.closeConfirm.canSuspend = true, true
		view := viewText(m)
		for _, want := range wants {
			if !strings.Contains(view, want) {
				t.Errorf("%d rows: missing %q:\n%s", height, want, view)
			}
		}
	}
}

func TestAddRowsNeverPushARunOut(t *testing.T) {
	runs := make([]model.Run, 0, 12)
	for i := range 12 {
		run := boardRun("run-"+string(rune('a'+i)), time.Minute)
		run.Status, run.StatusMsg = model.RunWorking, "working"
		run.IssueID = "OFF-" + string(rune('a'+i))
		runs = append(runs, run)
	}
	m, _ := inboxModel(t, 80, 18, runs...)
	if view := viewText(m); strings.Contains(view, "+ new agent") {
		t.Fatalf("the add row takes space from runs:\n%s", view)
	}
}
