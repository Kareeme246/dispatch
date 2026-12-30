package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/tools"
)

func resize(m *Model, w, h int) string {
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return viewText(m)
}

func TestPhoneShowsOnePaneAndDrillsDown(t *testing.T) {
	m := guardModel(t)
	m.activePane = paneProjects
	list := resize(m, 46, 30)
	if !strings.Contains(list, "projects") || !strings.Contains(list, "hosts") || strings.Contains(list, "history") {
		t.Fatalf("expected only the project list:\n%s", list)
	}

	sendKey(m, "enter")
	work := viewText(m)
	if strings.Contains(work, "hosts") || !strings.Contains(work, "history") {
		t.Fatalf("expected only the workspace after enter:\n%s", work)
	}
	if first := strings.Split(work, "\n")[0]; !strings.Contains(first, "alpha") {
		t.Fatalf("the workspace does not name its project: %q", first)
	}

	sendKey(m, "esc")
	if back := viewText(m); !strings.Contains(back, "hosts") {
		t.Fatalf("esc did not return to the project list:\n%s", back)
	}
}

func TestFoldingKeepsTheSelection(t *testing.T) {
	m, _ := inboxModel(t, 46, 42, boardRun("run-a", time.Hour), permissionRun("run-b", "OFF-21", testPrompt, "h1", time.Minute))
	m.selectProjectByName("alpha")
	sendKey(m, "j")
	want, _ := m.selectedRun()

	unfolded := resize(m, 90, 42)
	if !strings.Contains(unfolded, "projects") || !strings.Contains(unfolded, "history") {
		t.Fatalf("expected both panes when unfolded:\n%s", unfolded)
	}
	folded := resize(m, 46, 18)
	if strings.Contains(folded, "projects") {
		t.Fatalf("expected one pane when folded:\n%s", folded)
	}
	if got, _ := m.selectedRun(); got.ID != want.ID || !strings.Contains(folded, "OFF-21") {
		t.Fatalf("folding moved the selection from %s to %s:\n%s", want.ID, got.ID, folded)
	}
}

func TestSmallDialogsKeepTheirButtons(t *testing.T) {
	buttons := map[string][]string{
		"close-confirm":            {"close & discard", "esc cancel", " b"},
		"release-confirm":          {"keep tracking", " d"},
		"prune":                    {"prune", "esc cancel"},
		"issue-editor":             {"^S create", "esc cancel", "Title"},
		"settings-harnesses":       {"↵ toggle", "esc close", "▸"},
		"settings-connectors-form": {"↵ save", "esc back", "▸ api key"},
		"settings-sandbox-form":    {"^S save", "esc back", "▸ provider"},
		"add-project-manual":       {"↵ add project", "esc back", "▸ path"},
		"add-host-alias":           {"↵ continue", "esc back", "▸ alias"},
		"add-host-root":            {"↵ add host", "esc back", "▸ projects root"},
		"onboarding-tools":         {"↵ next", "esc finish", "▸"},
		"help":                     {"esc close"},
	}
	for _, size := range [][2]int{{46, 42}, {46, 18}, {34, 28}, {96, 8}, {32, 8}} {
		for _, tc := range layoutCases() {
			want, ok := buttons[tc.name]
			if !ok {
				continue
			}
			t.Run(fmt.Sprintf("%s-%dx%d", tc.name, size[0], size[1]), func(t *testing.T) {
				m := guardModel(t)
				m.width, m.height = size[0], size[1]
				tc.setup(t, m)
				view := viewText(m)
				for _, text := range want {
					if !strings.Contains(view, text) {
						t.Errorf("%q is not on screen:\n%s", text, view)
					}
				}
			})
		}
	}
}

func TestSmallDialogsScrollToEveryLine(t *testing.T) {
	for name, want := range map[string]string{
		"prune":           "Skipped 1",
		"close-confirm":   "Worktree:",
		"release-confirm": "merges.",
	} {
		for _, tc := range layoutCases() {
			if tc.name != name {
				continue
			}
			m := guardModel(t)
			m.width, m.height = 32, 8
			tc.setup(t, m)
			seen := false
			for range 60 {
				seen = seen || strings.Contains(viewText(m), want)
				sendKey(m, "j")
			}
			if !seen {
				t.Errorf("%s: %q cannot be reached:\n%s", name, want, viewText(m))
			}
		}
	}
}

func TestOverlayTabBarKeepsActiveTabVisible(t *testing.T) {
	st := defaultStyles()
	labels := []string{"project", "harnesses", "tools", "connectors", "workflow", "about"}
	for width := 16; width <= 60; width++ {
		for active, label := range labels {
			items := make([]tabItem, 0, len(labels))
			for i, l := range labels {
				items = append(items, tabItem{label: l, active: i == active, badge: i == 2})
			}
			bar := xansi.Strip(renderOverlayTabBar(st, items, width))
			if lipgloss.Width(bar) > width || !strings.Contains(bar, label) {
				t.Fatalf("width %d: %s is hidden in %q", width, label, bar)
			}
		}
	}
}

func TestShortDetailScrollsItsHeader(t *testing.T) {
	m := guardModel(t)
	m.openRunDetail(guardRuns()[0], "")
	resize(m, 46, 10)
	seen := false
	for range 40 {
		seen = seen || strings.Contains(viewText(m), "EXECUTION")
		sendKey(m, "j")
	}
	if !seen {
		t.Fatalf("run detail body cannot be reached:\n%s", viewText(m))
	}
}

func TestPhoneApprovesAfterReadingThePrompt(t *testing.T) {
	m, acts := inboxModel(t, 34, 12, permissionRun("run-a", "OFF-21", testPrompt, "h1", time.Minute))
	m.focusInbox()
	if view := viewText(m); !strings.Contains(view, "scroll") {
		t.Fatalf("a long card should say how to scroll:\n%s", view)
	}
	for range 30 {
		sendKey(m, "J")
	}
	cmd := sendKey(m, "a")
	if cmd == nil {
		t.Fatalf("approve did nothing: %s", m.toastText)
	}
	m.Update(cmd())
	if len(acts.acted) != 1 || acts.acted[0].Kind != model.ActionApprove {
		t.Fatalf("expected one approval, got %+v", acts.acted)
	}
}

func TestShortScreenKeepsWarningsToOneLine(t *testing.T) {
	m := guardModel(t)
	m.activePane, m.mainTab = paneMain, tabIssues
	m.resourceErr = "resource-monitor-axi --json failed: executable file not found in $PATH"
	view := resize(m, 34, 8)
	if !strings.Contains(view, "▲ resource-monitor-axi") || strings.Count(view, "gh#") < 3 {
		t.Fatalf("the warning crowds out the issues:\n%s", view)
	}
}

func TestShortWideInboxLinesUpWithTheList(t *testing.T) {
	m, _ := inboxModel(t, 150, 12, permissionRun("run-a", "OFF-21", strings.Repeat("line\n", 30)+"last", "h1", time.Minute))
	m.focusInbox()
	lines := strings.Split(viewText(m), "\n")
	if !strings.Contains(lines[0], "agents") || !strings.Contains(lines[0], "NEEDS YOU") || !strings.Contains(lines[1], "─┼─") {
		t.Fatalf("the two headers do not line up:\n%s", strings.Join(lines, "\n"))
	}
	for range 60 {
		drawn := strings.Contains(viewText(m), "│ last")
		m.syncInbox(true)
		if read := m.inbox.readHash == "h1"; read != drawn {
			t.Fatalf("prompt end drawn=%v but counted as read=%v:\n%s", drawn, read, viewText(m))
		}
		if drawn {
			return
		}
		sendKey(m, "J")
	}
	t.Fatalf("the end of the prompt was never drawn:\n%s", viewText(m))
}

func TestShortWizardShowsTheFocusedField(t *testing.T) {
	for _, size := range [][2]int{{32, 8}, {46, 10}, {96, 8}} {
		m := guardModel(t)
		m.activePane = paneMain
		resize(m, size[0], size[1])
		sendKey(m, "c")
		if m.wizard == nil {
			t.Fatal("no wizard opened")
		}
		sendKey(m, "enter")
		if view := viewText(m); !strings.Contains(view, "A title is required") || !strings.Contains(view, "┃") {
			t.Fatalf("%v: the title field or its error is off screen:\n%s", size, view)
		}
		typeText(m, "Fix it")
		sendKey(m, "tab")
		typeText(m, "zebra")
		if view := viewText(m); !strings.Contains(view, "zebra") {
			t.Fatalf("%v: the description being typed is off screen:\n%s", size, view)
		}
	}
}

func TestShortSettingsKeepTheSelectedRowVisible(t *testing.T) {
	for height := 8; height < shortBelowHeight; height++ {
		for _, toast := range []string{"", "Something else happened"} {
			m := guardModel(t)
			m.openSettings()
			m.settingsModal.tab = settingsTabHarnesses
			m.settingsModal.statusMsg = "claude enabled (saved) and a note long enough to need a second line"
			if toast != "" {
				m.setToast(toast, false)
			}
			if view := resize(m, 46, height); !strings.Contains(view, "▸ ") {
				t.Errorf("height %d, toast %q: the selected row is hidden:\n%s", height, toast, view)
			}
		}
	}
}

func TestPhoneFooterKeepsTheMainActionBesideAnUpdate(t *testing.T) {
	for _, width := range []int{32, 38, 46, 60} {
		m := guardModel(t)
		m.activePane, m.mainTab = paneMain, tabIssues
		m.updateNotice = &tools.UpdateNotice{CurrentVersion: "0.4.0", LatestVersion: "v0.5.0", UpdateAvail: true, CanSelfUpdate: true}
		lines := strings.Split(resize(m, width, 30), "\n")
		footer := lines[len(lines)-1]
		if !strings.Contains(footer, "dispatch enter") || !strings.Contains(footer, "↑") {
			t.Errorf("width %d: footer lost the action or the update: %q", width, footer)
		}
	}
}

func TestProjectListDoesNotActOnHiddenRuns(t *testing.T) {
	parked := boardRun("run-a", time.Hour)
	parked.Status, parked.WorktreePath, parked.Actions = model.RunParked, "/tmp/wt", nil
	m, acts := inboxModel(t, 46, 30, parked)
	m.activePane = paneProjects
	for _, key := range []string{"u", "p"} {
		m.toastText = ""
		if cmd := sendKey(m, key); cmd != nil || m.toastText == "" {
			t.Errorf("%s acted on a run that is not on screen (toast %q)", key, m.toastText)
		}
	}
	if len(acts.forwards) != 0 {
		t.Errorf("forwarded a hidden run: %+v", acts.forwards)
	}
}

func TestSettingsFillTheHeightOnlyOnPhones(t *testing.T) {
	for width, full := range map[int]bool{46: true, 71: true, 72: false, 75: false, 80: false} {
		m := guardModel(t)
		m.openSettings()
		first := strings.Split(resize(m, width, 50), "\n")[0]
		if got := strings.Contains(first, "┌"); got != full {
			t.Errorf("width %d: full height %v, want %v", width, got, full)
		}
	}
}
