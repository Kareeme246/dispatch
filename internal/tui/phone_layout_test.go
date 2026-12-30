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
