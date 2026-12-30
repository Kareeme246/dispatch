package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/Kareeme246/dispatch/internal/model"
)

func paletteModel(t *testing.T, width, height int) (*Model, *fakeActionState) {
	t.Helper()
	working := model.Run{
		ID: "run-work", Project: "alpha", Source: "linear", IssueID: "OFF-26", IssueTitle: "Docker half", Status: model.RunWorking,
		Harness: "claude", Model: "opus", AssignedHost: "pro16", RexSessionID: "s", RexBlockID: "b", WorktreePath: "/tmp/wt",
		Sandbox: model.RunSandbox{Provider: model.SandboxNone},
	}
	return inboxModel(t, width, height, boardRun("run-board", 12*time.Minute), working)
}

func openPaletteOn(t *testing.T, m *Model, runID string) {
	t.Helper()
	if runID != "" {
		selectAgentByID(t, m, runID)
	}
	sendKey(m, "ctrl+p")
	if m.palette == nil {
		t.Fatal("ctrl+p did not open the palette")
	}
}

func paletteTitles(m *Model) []string {
	var titles []string
	for _, entry := range m.paletteEntries() {
		titles = append(titles, entry.title)
	}
	return titles
}

func TestPaletteStartsWithTheSelectedRunAndGroups(t *testing.T) {
	m, _ := paletteModel(t, 120, 40)
	openPaletteOn(t, m, "run-work")
	view := viewText(m)
	for _, want := range []string{
		"type a command, issue, agent or project", "close  esc", "OFF-26 · Docker half", "Jump to the agent", "NEEDS YOU",
		"Answer OFF-17, Lavish review", "ANYWHERE", "New agent without an issue", "cli: dispatch run focus run-work", "more ↓",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(view, "Open host") {
		t.Error("the palette offers to open a host")
	}
	if t.Failed() {
		t.Log(view)
	}
}

func TestPaletteShowsWhyAnEntryIsBlockedAndSkipsIt(t *testing.T) {
	m, _ := paletteModel(t, 120, 40)
	openPaletteOn(t, m, "run-work")
	refused := map[string]string{}
	for _, entry := range m.paletteEntries() {
		if entry.refused != "" {
			refused[entry.title] = entry.refused
			if entry.key != "" || entry.cli != "" {
				t.Errorf("%s is blocked but shows a key or CLI command", entry.title)
			}
		}
	}
	if refused["Resume in the kept worktree"] == "" || refused["Open the pull request"] != "it has no pull request" {
		t.Fatalf("unexpected reasons: %v", refused)
	}
	for range 40 {
		entry, ok := findEntry(m.paletteEntries(), m.palette.selected)
		if !ok || entry.refused != "" {
			t.Fatalf("the cursor stopped on %q (%s)", entry.title, entry.refused)
		}
		sendKey(m, "down")
	}
	last := m.palette.selected
	sendKey(m, "ctrl+k")
	if m.palette.selected == last {
		t.Fatal("ctrl+k did not move up")
	}
	sendKey(m, "ctrl+j")
	if m.palette.selected != last {
		t.Fatal("ctrl+j did not move down")
	}
}

func TestPaletteFindsRunsIssuesProjectsAndCommands(t *testing.T) {
	m, _ := paletteModel(t, 120, 40)
	m.issues, m.issuesProject = []model.Issue{{Source: "github", ID: "42", Title: "Mouse scroll"}}, m.selectedProjectName
	for query, want := range map[string]string{
		"pro16":        "OFF-26, Docker half",
		"opus":         "OFF-26, Docker half",
		"run-work":     "OFF-26, Docker half",
		"mouse":        "Dispatch gh#42, Mouse scroll",
		"beta":         "Open beta",
		"settings":     "Settings",
		"add proj":     "Add a project",
		"docker pro16": "OFF-26, Docker half",
	} {
		sendKey(m, "ctrl+p")
		for _, r := range query {
			sendKey(m, string(r))
		}
		if titles := paletteTitles(m); len(titles) == 0 || titles[0] != want {
			t.Errorf("%q found %v, want %q first", query, titles, want)
		}
		sendKey(m, "esc")
		if m.palette == nil || m.palette.input.Value() != "" {
			t.Fatal("the first esc must only clear the text")
		}
		sendKey(m, "esc")
		if m.palette != nil {
			t.Fatal("the second esc must close")
		}
	}
	sendKey(m, "ctrl+p")
	for _, r := range "zzqq" {
		sendKey(m, string(r))
	}
	if view := viewText(m); !strings.Contains(view, "Nothing matches") {
		t.Fatalf("no empty text:\n%s", view)
	}
	sendKey(m, "enter")
	if m.palette == nil {
		t.Fatal("enter on an empty list closed the palette")
	}
	sendKey(m, "ctrl+p")
	if m.palette != nil {
		t.Fatal("ctrl+p did not close the palette")
	}
}

func TestPaletteRunsTheSameCodeAsTheKey(t *testing.T) {
	m, _ := paletteModel(t, 120, 40)
	openPaletteOn(t, m, "run-work")
	typePalette(m, "settings")
	sendKey(m, "enter")
	if m.palette != nil || m.settingsModal == nil {
		t.Fatal("Settings did not open")
	}
	sendKey(m, "ctrl+p")
	if m.palette != nil {
		t.Fatal("the palette opened over a dialog")
	}
	sendKey(m, "esc")

	openPaletteOn(t, m, "run-work")
	typePalette(m, "off-17")
	sendKey(m, "enter")
	if !m.inboxFocused() || m.inbox.runID != "run-board" {
		t.Fatalf("a waiting run must open its card, inbox=%v run=%s", m.inboxFocused(), m.inbox.runID)
	}
	sendKey(m, "esc")

	m.issues, m.issuesProject = []model.Issue{{Source: "github", ID: "42", Title: "Mouse scroll"}}, m.selectedProjectName
	sendKey(m, "ctrl+p")
	typePalette(m, "mouse")
	sendKey(m, "enter")
	if m.wizard == nil || len(m.wizard.issues) != 1 || m.wizard.issues[0].ID != "42" {
		t.Fatal("an issue must open the dispatch steps")
	}
	sendKey(m, "ctrl+p")
	if m.palette != nil {
		t.Fatal("the palette opened over the dispatch steps")
	}
}

func typePalette(m *Model, text string) {
	for _, r := range text {
		sendKey(m, string(r))
	}
}

func TestPaletteRechecksARunThatChanged(t *testing.T) {
	m, acts := paletteModel(t, 120, 40)
	openPaletteOn(t, m, "run-work")
	typePalette(m, "suspend")
	if entry, _ := findEntry(m.paletteEntries(), m.palette.selected); entry.title != "Suspend, keep the worktree" {
		t.Fatalf("selected %q", entry.title)
	}
	ended := m.runs[len(m.runs)-1]
	for _, run := range m.runs {
		if run.ID == "run-work" {
			ended = run
		}
	}
	ended.Status = model.RunFinished
	pushRuns(m, boardRun("run-board", 12*time.Minute), ended)
	pumpCmd(m, sendKey(m, "enter"))
	if m.palette == nil || m.palette.note == "" || m.hasDialog() || len(acts.acted) != 0 {
		t.Fatal("enter acted on a run that can no longer be suspended")
	}
	pushRuns(m, boardRun("run-board", 12*time.Minute))
	pumpCmd(m, sendKey(m, "enter"))
	if m.palette == nil || !strings.Contains(m.palette.note, "no longer") && len(m.paletteEntries()) != 0 {
		t.Fatalf("enter acted on a run that is gone, note=%q", m.palette.note)
	}
}

func TestPaletteNeverApprovesFromTheList(t *testing.T) {
	m, _ := inboxModel(t, 160, 45, permissionRun("run-a", "OFF-21", testPrompt, "h1", time.Minute))
	openPaletteOn(t, m, "run-a")
	for _, title := range paletteTitles(m) {
		if strings.HasPrefix(title, "Approve") {
			t.Fatalf("%q offered without the prompt on screen", title)
		}
	}
	sendKey(m, "esc")
	sendKey(m, "tab")
	sendKey(m, "ctrl+p")
	if !strings.Contains(strings.Join(paletteTitles(m), "\n"), "Approve the prompt") {
		t.Fatal("approve is missing for the focused card")
	}
}

func TestPaletteFitsEverySize(t *testing.T) {
	for _, theme := range []string{"dark", "light"} {
		for _, size := range [][2]int{{60, 14}, {80, 24}, {120, 34}, {160, 42}} {
			m, _ := paletteModel(t, size[0], size[1])
			if theme == "light" {
				m.styles = stylesFromTheme(FromTerminalPalette("light", TerminalPalette{Background: "#ffffff", Foreground: "#1a1a1a"}))
			}
			openPaletteOn(t, m, "run-work")
			for range 30 {
				view := viewText(m)
				lines := strings.Split(view, "\n")
				if len(lines) != size[1] {
					t.Fatalf("%v: %d lines", size, len(lines))
				}
				for _, line := range lines {
					if lipgloss.Width(line) > size[0] {
						t.Fatalf("%v: %q is too wide", size, line)
					}
				}
				entry, _ := findEntry(m.paletteEntries(), m.palette.selected)
				if !strings.Contains(view, entry.title[:minInt(len(entry.title), 12)]) {
					t.Fatalf("%v: selected entry %q is off screen:\n%s", size, entry.title, view)
				}
				sendKey(m, "down")
			}
		}
	}
}

func TestPaletteTakesPastedText(t *testing.T) {
	m, _ := paletteModel(t, 120, 40)
	openPaletteOn(t, m, "")
	m.Update(tea.PasteMsg{Content: "settings"})
	if titles := paletteTitles(m); len(titles) == 0 || titles[0] != "Settings" {
		t.Fatalf("pasted text did not filter: %v", titles)
	}
}

func TestPaletteNeverShowsAHeadingWithoutAnEntry(t *testing.T) {
	m, _ := paletteModel(t, 80, 24)
	openPaletteOn(t, m, "run-work")
	entries := m.paletteEntries()
	headings := map[string]bool{}
	for _, entry := range entries {
		headings[" "+entry.group] = true
	}
	for rows := 3; rows <= 24; rows++ {
		m.palette.offset = 0
		m.palette.selectFirst(entries)
		for range 2 {
			for range entries {
				lines, _ := m.paletteWindow(entries, 74, rows)
				if len(lines) != minInt(rows, len(m.paletteLines(entries, 74))) {
					t.Fatalf("%d rows: the list changed height to %d", rows, len(lines))
				}
				if strings.TrimSpace(xansi.Strip(lines[0])) == "" {
					t.Fatalf("%d rows: the list starts with an empty row", rows)
				}
				for i, line := range lines {
					if headings[xansi.Strip(line)] && (i == len(lines)-1 || strings.TrimSpace(xansi.Strip(lines[i+1])) == "") {
						t.Fatalf("%d rows: heading %q has no entry under it", rows, xansi.Strip(line))
					}
				}
				m.palette.move(entries, 1)
			}
			for range entries {
				m.palette.move(entries, -1)
			}
		}
	}
}

func TestPaletteMatchesOnlyFromWordStarts(t *testing.T) {
	for _, tc := range []struct {
		query, text string
		want        matchTier
	}{
		{"pro", "Dispatch gh#44, Support mouse scroll", tierNone},
		{"pro", "Dispatch gh#43, Add host headroom panel", tierNone},
		{"pro", "Review in a split Rex block", tierNone},
		{"une", "Prune old runs and worktrees", tierNone},
		{"nai", "New agent without an issue", tierWordStarts},
		{"prune", "Prune old runs and worktrees", tierPrefix},
		{"sus", "Suspend, keep the worktree", tierPrefix},
		{"pro16", "working · codex gpt-5 · pro16", tierPrefix},
		{"#44", "Dispatch gh#44, Support mouse scroll", tierPrefix},
	} {
		if got, _, _ := matchTierOf(tc.query, tc.text); got != tc.want {
			t.Errorf("%q in %q: tier %d, want %d", tc.query, tc.text, got, tc.want)
		}
	}
	ranked := rankEntries([]paletteEntry{
		{id: "hidden", title: "Something", hidden: "alpha pro"},
		{id: "starts", title: "Prune old runs"},
		{id: "prefix", title: "Add a project"},
		{id: "exact", title: "Go pro"},
	}, "pro")
	var ids []string
	for _, entry := range ranked {
		ids = append(ids, entry.id)
	}
	if got := strings.Join(ids, " "); got != "exact prefix starts hidden" {
		t.Fatalf("order %q", got)
	}
}

func TestPaletteKeepsTitleAndNoteApart(t *testing.T) {
	m, _ := paletteModel(t, 80, 24)
	openPaletteOn(t, m, "run-work")
	run := model.Run{ID: "run-x", IssueID: "OFF-28", Source: "linear", Status: model.RunWorking, Harness: "codex", Model: "gpt-5", AssignedHost: "pro16"}
	for title, want := range map[string]string{
		"Prune worktrees":                                            "   working · codex gpt-5 · pro16",
		"Prune stale worktrees on servers":                           "   working · codex · pro16",
		"Prune the stale worktrees on every server":                  "   working · pro16",
		"Prune the stale worktrees on every server that we ever had": "…   working · pro16",
	} {
		run.IssueTitle = title
		entry, ok := m.runEntry(run).match("pro16")
		row := xansi.Strip(m.renderPaletteEntry(entry, 74, false))
		if !ok || !strings.HasSuffix(row, want+" ") || lipgloss.Width(row) != 74 {
			t.Errorf("%q: row %q, want it to end with %q", title, row, want)
		}
		note, hits := entry.fitNote(70)
		if runes := []rune(note); len(hits) != 5 || string(runes[hits[0]:hits[4]+1]) != "pro16" {
			t.Errorf("%q: marks %v in %q", title, hits, note)
		}
	}
}
