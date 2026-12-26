package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/Kareeme246/dispatch/internal/model"
)

func approveDispatch(t *testing.T, m *Model, lastAnswer string) tea.Cmd {
	t.Helper()
	pumpCmd(m, sendKey(m, lastAnswer))
	if m.wizard == nil || m.wizard.currentStep() != stepConfirm {
		t.Fatalf("expected the last answer to open the confirm step, got wizard=%+v", m.wizard)
	}
	return sendKey(m, "y")
}

func TestOnlyApprovalOnTheConfirmStepDispatches(t *testing.T) {
	for _, task := range []string{"1", "2", "3"} {
		for _, key := range []string{"l", "right", "e", "enter", "1"} {
			t.Run(task+"/"+key, func(t *testing.T) {
				m, daemon, _, _ := newTestHarnessModel(t)
				m.activePane = paneMain
				m.mainTab = tabIssues
				sendKey(m, "d")
				clock := time.Now()
				m.wizard.now = func() time.Time { return clock }
				sendKey(m, task)
				for range 40 {
					clock = clock.Add(100 * time.Millisecond)
					press := key
					if m.wizard.currentStep() == stepContext {
						press = "enter"
					}
					pumpCmd(m, sendKey(m, press))
					if m.wizard == nil {
						t.Fatalf("%q closed the wizard without approval", key)
					}
				}
				if m.wizard.currentStep() != stepConfirm || len(daemon.startedReqs) != 0 {
					t.Fatalf("%q reached step %q with %d runs started", key, m.wizard.stepTitle(m.wizard.currentStep()), len(daemon.startedReqs))
				}
				pumpCmd(m, sendKey(m, "y"))
				if m.wizard != nil || len(daemon.startedReqs) != 1 {
					t.Fatalf("y should dispatch once, got %d runs", len(daemon.startedReqs))
				}
			})
		}
	}
}

func TestDeliberateEnterDispatchesFromTheConfirmStep(t *testing.T) {
	w := wizardAt(t, stepMerge, map[wizardStep]string{stepTask: string(model.TaskImplement)})
	clock := time.Now()
	w.now = func() time.Time { return clock }
	w.update(keyPress("enter"))
	clock = clock.Add(enterRestTime / 2)
	if done, _, _, _ := w.update(keyPress("enter")); done || w.currentStep() != stepConfirm {
		t.Fatalf("a repeated Enter dispatched (done=%v)", done)
	}
	clock = clock.Add(enterRestTime)
	if done, _, req, _ := w.update(keyPress("enter")); !done || req.Harness == "" {
		t.Fatalf("a deliberate Enter should dispatch, done=%v req=%+v", done, req)
	}
}

func TestApprovalKeyDoesNothingBeforeTheConfirmStep(t *testing.T) {
	for step := stepTask; step < stepConfirm; step++ {
		w := newOptionsWizard(t, agyInfo())
		w.steps = []wizardStep{step, stepConfirm}
		w.stepIdx = 0
		w.syncCursorForCurrentStep()
		if done, _, _, _ := w.update(keyPress("y")); done || w.currentStep() != step {
			t.Errorf("y on %q: done=%v, moved to %q", w.stepTitle(step), done, w.stepTitle(w.currentStep()))
		}
	}
}

func TestConfirmStepGoesBackAndIgnoresPaste(t *testing.T) {
	for _, key := range []string{"esc", "q", "h", "left", "backspace"} {
		w := wizardAt(t, stepConfirm, map[wizardStep]string{stepMerge: string(model.MergeHuman)})
		if done, _, _, _ := w.update(tea.PasteMsg{Content: "y"}); done {
			t.Fatal("a paste must not approve a dispatch")
		}
		done, cancelled, _, _ := w.update(keyPress(key))
		if done || cancelled || w.steps[w.stepIdx+1] != stepConfirm {
			t.Errorf("%q: done=%v cancelled=%v step=%q", key, done, cancelled, w.stepTitle(w.currentStep()))
		}
	}
}

func TestConfirmPromptStaysVisibleInShortTerminals(t *testing.T) {
	w := wizardAt(t, stepConfirm, map[wizardStep]string{stepTask: string(model.TaskDesignImplement)})
	w.issues = []model.Issue{{ID: "OFF-4"}, {ID: "OFF-6"}}
	for _, height := range []int{12, 16, 21, 34} {
		view := xansi.Strip(strings.Join(w.renderVerticalAccordion(defaultStyles(), 50, height, ""), "\n"))
		for _, want := range []string{"confirm", "these 2 issues?", "Enter/y dispatch"} {
			if !strings.Contains(view, want) {
				t.Errorf("height %d: missing %q:\n%s", height, want, view)
			}
		}
	}
}

func TestHighlightedRowsKeepTextHierarchy(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	st := m.styles
	if colourHex(st.highlighted(st.rowMuted).GetForeground()) == colourHex(st.rowSelected.GetForeground()) {
		t.Fatal("muted text must stay dimmer than the title when highlighted")
	}
	background := strings.TrimSuffix(bgSequence(st.rowSelected.GetBackground()), "m")
	assertHighlighted := func(name, row string) {
		t.Helper()
		if got := xansi.StringWidth(row); got != 90 {
			t.Errorf("%s: width %d, want 90", name, got)
		}
		for _, part := range strings.Split(row, "\x1b[m") {
			if xansi.StringWidth(part) > 0 && !strings.Contains(part, background) && !strings.Contains(part, "48;2;") {
				t.Errorf("%s: %q lost the highlight background", name, part)
			}
		}
	}

	run := model.Run{Project: "alpha", Source: "linear", IssueID: "OFF-4", IssueTitle: "Hide the card", Status: model.RunWorking, StatusMsg: "Running tests", Harness: "claude", AssignedHost: "pro16"}
	for name, lines := range map[string][]string{
		"history": m.renderHistoryItem(run, runColumns{}, 92, true, true),
		"agents":  m.renderAgentItem(run, groupWorking, runColumns{}, 92, true, true, time.Now()),
	} {
		_, title, _ := strings.Cut(lines[0], " ")
		subtext := strings.TrimPrefix(lines[1], "  ")
		assertHighlighted(name+" title", title)
		assertHighlighted(name+" subtext", subtext)
		if !strings.Contains(title, st.rowSelected.Render("Hide the card")) {
			t.Errorf("%s: title lost its emphasis: %q", name, title)
		}
		if message := st.highlighted(st.rowMuted).Render("Running tests"); name == "agents" && !strings.Contains(subtext, message) {
			t.Errorf("subtext is not muted: %q", subtext)
		}
	}
	for _, issue := range []model.Issue{
		{Source: "github", ID: "42", Title: "Plain", State: "open"},
		{Source: "linear", ID: "OFF-4", Title: "Rich", Labels: []string{"bug", "ui"}, Assignee: "sam"},
	} {
		m.issues = []model.Issue{issue}
		assertHighlighted(issue.Title, m.renderIssueRow(issue, 90, true, false))
	}
}
