package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	xansi "github.com/charmbracelet/x/ansi"
)

func TestNoHeaderBarAndBorderlessLayout(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 36

	lay := m.computeLayout()
	if lay.paneOuterH != m.height-1 {
		t.Fatalf("expected body height m.height-1 (%d), got %d", m.height-1, lay.paneOuterH)
	}
	rows := strings.Split(viewText(m), "\n")
	if !strings.Contains(rows[1], "projects") || !strings.Contains(rows[1], "agents") {
		t.Fatalf("expected the pane titles and tabs on the second row (below hint row) with no header bar, got %q", rows[1])
	}
	if !strings.Contains(rows[3], "+ add project") {
		t.Fatalf("expected lists to start on the fourth row of borderless panes, got %q", rows[3])
	}
	if lay.leftOuterW < 22 || lay.leftOuterW > 34 {
		t.Fatalf("expected leftOuterW within [22,34], got %d", lay.leftOuterW)
	}
	if lay.leftOuterW+1+lay.mainOuterW != m.width {
		t.Fatalf("expected exact 2-column width sum %d, got %d+1+%d", m.width, lay.leftOuterW, lay.mainOuterW)
	}

	view := viewText(m)
	for _, forbidden := range []string{"DISPATCH", "daemon offline", "daemon (", "╭", "╮", "╰", "╯"} {
		if strings.Contains(view, forbidden) {
			t.Fatalf("expected no header bar or rounded box borders (%q) in borderless view:\n%s", forbidden, view)
		}
	}
	for _, expected := range []string{"projects", "agents 2", "hosts", "issues", "│", "─"} {
		if !strings.Contains(view, expected) {
			t.Fatalf("expected %q in borderless 2-column view:\n%s", expected, view)
		}
	}

	lines := strings.Split(view, "\n")
	if len(lines) != m.height {
		t.Fatalf("expected exact rendered height %d (bodyH + 1 footer), got %d", m.height, len(lines))
	}
}

func TestAgentRowWorkingSelectedDoesNotWrapOrClipHeader(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 36
	m.activePane = paneMain
	m.mainTab = tabAgents
	m.runs = []model.Run{
		{
			ID:           "run-working",
			Project:      "alpha",
			Source:       "github",
			IssueID:      "509",
			Harness:      "claude",
			Model:        "sonnet",
			AssignedHost: "worker1.local",
			Status:       model.RunWorking,
			StatusMsg:    "Look up SwiftUI view modifiers and verify long status text truncation",
		},
		{
			ID:           "run-failed",
			Project:      "alpha",
			Source:       "github",
			IssueID:      "509",
			Harness:      "claude",
			Model:        "sonnet",
			AssignedHost: "worker1.local",
			Status:       model.RunFailed,
			ErrorMsg:     "acquire worktree: remote treehouse get failed",
		},
	}

	for _, cursor := range []int{0, 1} {
		m.agentCursor = cursor
		view := viewText(m)
		lines := strings.Split(view, "\n")
		if len(lines) != m.height {
			t.Fatalf("cursor=%d: expected exact height %d, got %d lines:\n%s", cursor, m.height, len(lines), view)
		}
		topLine := lines[1]
		if !strings.Contains(topLine, "projects") || !strings.Contains(topLine, "agents") || !strings.Contains(topLine, "issues") {
			t.Fatalf("cursor=%d: expected tab line to retain projects/agents/issues, got %q", cursor, topLine)
		}
		if cursor == 0 {
			workingRow := lines[4]
			if !strings.Contains(workingRow, "⠋ ◇ gh#509") {
				t.Fatalf("expected working agent icon and gh#509 on the same line, got line3=%q line4=%q", lines[3], lines[4])
			}
		}
	}
}

func TestSingleFocusHighlightInvariant(t *testing.T) {

	selectBgANSI := bgSequence(lipgloss.Color(KanagawaTheme().Surface1))

	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 36

	for _, tabIdx := range []int{0, 1} {
		m.mainTab = mainTab(tabIdx)
		m.activePane = paneProjects
		lay := m.computeLayout()

		leftView := m.renderProjectsPane(lay)
		mainView := m.renderMainPane(lay)
		if !strings.Contains(withoutCaps(m, leftView), selectBgANSI) {
			t.Fatalf("tab=%d paneProjects: expected selected background in projects pane", tabIdx)
		}
		if strings.Contains(withoutCaps(m, mainView), selectBgANSI) {
			t.Fatalf("tab=%d paneProjects: expected ZERO selected background in unfocused main pane:\n%s", tabIdx, mainView)
		}
		fullView := viewRaw(m)
		bgLines := 0
		for _, line := range strings.Split(fullView, "\n") {
			if strings.Contains(withoutCaps(m, line), selectBgANSI) {
				bgLines++
			}
		}
		if bgLines != 1 {
			t.Fatalf("tab=%d paneProjects: expected exactly 1 highlighted row across entire screen, got %d", tabIdx, bgLines)
		}

		m.activePane = paneMain
		leftView = m.renderProjectsPane(lay)
		mainView = m.renderMainPane(lay)
		if strings.Contains(withoutCaps(m, leftView), selectBgANSI) {
			t.Fatalf("tab=%d paneMain: expected ZERO selected background in unfocused projects pane:\n%s", tabIdx, leftView)
		}
		if !strings.Contains(leftView, "• alpha") || !strings.Contains(leftView, "+ add project") {
			t.Fatalf("tab=%d paneMain: expected subtle non-highlighted markers in unfocused projects pane:\n%s", tabIdx, leftView)
		}
		if !strings.Contains(withoutCaps(m, mainView), selectBgANSI) {
			t.Fatalf("tab=%d paneMain: expected selected background in focused main pane", tabIdx)
		}
		fullView = viewRaw(m)
		bgLines = 0
		for _, line := range strings.Split(fullView, "\n") {
			if strings.Contains(withoutCaps(m, line), selectBgANSI) {
				bgLines++
			}
		}
		if want := 2 - tabIdx; bgLines != want {
			t.Fatalf("tab=%d paneMain: expected one highlighted item of %d lines across entire screen, got %d", tabIdx, want, bgLines)
		}
	}
}

func TestWorkspaceTabsMutuallyExclusive(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabAgents

	agentsView := viewText(m)
	if !strings.Contains(agentsView, "agents 2") || !strings.Contains(agentsView, "hosts") || !strings.Contains(agentsView, "Editing app.go") {
		t.Fatalf("expected Agents list and hosts sidebar on Agents tab:\n%s", agentsView)
	}
	if strings.Contains(agentsView, "Implement TUI dashboard") || strings.Contains(agentsView, "Add host headroom panel") {
		t.Fatalf("Agents tab must NEVER render Issues list simultaneously:\n%s", agentsView)
	}

	ghCmd := sendKey(m, "e")
	pumpCmd(m, ghCmd)
	if m.currentTab() != tabIssues {
		t.Fatalf("expected Issues tab (1) after e, got %d", m.currentTab())
	}
	issuesView := viewText(m)
	if !strings.Contains(issuesView, "gh#42") || !strings.Contains(issuesView, "Implement TUI dashboard") {
		t.Fatalf("expected source-badged issues on the Issues tab:\n%s", issuesView)
	}
	if strings.Contains(issuesView, "Editing app.go") || strings.Contains(issuesView, "[Linear]") || strings.Contains(issuesView, "[GitHub]") {
		t.Fatalf("Issues tab must not render Agents rows or per-source tabs:\n%s", issuesView)
	}

	sendKey(m, "e")
	if m.currentTab() != tabHistory {
		t.Fatalf("expected e from Issues to move to History, got %d", m.currentTab())
	}
	historyView := viewText(m)
	if strings.Contains(historyView, "Editing app.go") || strings.Contains(historyView, "Implement TUI dashboard") {
		t.Fatalf("History tab must not render live agents or issues:\n%s", historyView)
	}
	sendKey(m, "e")
	if m.currentTab() != tabAgents {
		t.Fatalf("expected e from History to wrap back to Agents, got %d", m.currentTab())
	}
	sendKey(m, "q")
	if m.currentTab() != tabHistory {
		t.Fatalf("expected q from Agents to wrap to History, got %d", m.currentTab())
	}
}

func TestKeyBindingsLoadFromTOMLOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.toml")
	if err := os.WriteFile(path, []byte(`
[keys.main]
o = "jump_to_block"
b = "no_op"
z = "launch_rockets"

[keys.detail]
c = "back"

[keys.sidebar]
x = "quit"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	km, warnings := loadKeyMap(path)
	if km.action(ctxMain, "o") != actJumpToBlock || km.action(ctxMain, "b") != "" {
		t.Fatalf("expected o rebound to jump_to_block and b unbound")
	}
	if km.action(ctxDetail, "c") != actBack || km.action(ctxDetail, "esc") != actBack {
		t.Fatalf("expected c added to back while defaults stay")
	}
	if km.action(ctxMain, "a") != "" {
		t.Fatalf("expected no default binding for a")
	}
	joined := strings.Join(warnings, "\n")
	if !strings.Contains(joined, "launch_rockets") || !strings.Contains(joined, "[keys.sidebar]") {
		t.Fatalf("expected warnings for the unknown action and section, got %v", warnings)
	}

	if _, missing := loadKeyMap(filepath.Join(t.TempDir(), "absent.toml")); len(missing) != 0 {
		t.Fatalf("expected no warnings when there is no keys.toml, got %v", missing)
	}
}

func TestReboundKeysDriveTheTUIAndHelp(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	path := filepath.Join(m.cfg.BaseDir, "keys.toml")
	if err := os.WriteFile(path, []byte("[keys.main]\no = \"jump_to_block\"\nb = \"no_op\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.keys, _ = loadKeyMap(path)
	m.activePane = paneMain
	m.mainTab = tabAgents
	m.agentCursor = 0

	pumpCmd(m, sendKey(m, "b"))
	if len(daemon.focusedIDs) != 0 {
		t.Fatalf("expected the unbound b to do nothing, got %v", daemon.focusedIDs)
	}
	pumpCmd(m, sendKey(m, "o"))
	if len(daemon.focusedIDs) != 1 {
		t.Fatalf("expected o to jump to the agent block after rebinding")
	}
	m.toastText, m.toastCLI = "", ""
	if !strings.Contains(viewText(m), "jump o") {
		t.Fatalf("expected the footer hint to follow the rebinding:\n%s", viewText(m))
	}
	m.width = 140
	m.height = 40
	sendKey(m, "?")
	help := viewText(m)
	if !strings.Contains(help, "Jump to the agent") || !strings.Contains(help, "keys.toml") {
		t.Fatalf("expected the help screen generated from the keymap:\n%s", help)
	}
}

func TestIssueDescriptionAndCommentsRenderAsMarkdown(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.issueDetailCache[issueDetailKey("alpha", "github", "42")] = &model.IssueDetail{
		Issue: model.Issue{Source: "github", ID: "42", Title: "Implement TUI dashboard", State: "open"},
		Body:  "## Steps\n\n- **Bold** item\n- run `make test`\n\n```go\nfmt.Println(\"hi\")\n```\n\nSee [the docs](https://example.com/docs).",
		Comments: []model.IssueComment{
			{Author: "bob", Created: "1h ago", Body: "_Looks_ **great**"},
		},
	}
	m.activePane = paneMain
	pumpCmd(m, sendKey(m, "e"))
	m.issueCursor = 0

	preview := xansi.Strip(viewText(m))
	if !strings.Contains(preview, "Steps") || strings.Contains(preview, "**Bold**") {
		t.Fatalf("expected the issue preview rendered as markdown:\n%s", preview)
	}

	pumpCmd(m, sendKey(m, "i"))
	if m.issueDetail == nil {
		t.Fatalf("expected the issue detail view open")
	}
	view := xansi.Strip(viewText(m))
	for _, want := range []string{"Steps", "• Bold item", "make test", "fmt.Println", "the docs", "Looks great"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q in the rendered issue:\n%s", want, view)
		}
	}
	for _, raw := range []string{"**Bold**", "```", "- **", "_Looks_"} {
		if strings.Contains(view, raw) {
			t.Fatalf("expected markdown syntax %q to be rendered, not shown:\n%s", raw, view)
		}
	}
	for i, line := range strings.Split(view, "\n") {
		if w := lipgloss.Width(line); w > m.width {
			t.Fatalf("line %d is %d wide, over the %d-column window: %q", i, w, m.width, line)
		}
	}
}

func TestRenderMarkdownFitsTheWidthAndFallsBackToPlainText(t *testing.T) {
	long := strings.Repeat("word ", 40) + "\n\n\n\n" + "```\n" + strings.Repeat("x", 200) + "\n```"
	lines := renderMarkdown(long, 30)
	if len(lines) < 3 {
		t.Fatalf("expected wrapped markdown, got %q", lines)
	}
	prevBlank := false
	for _, line := range lines {
		if w := lipgloss.Width(line); w > 30 {
			t.Fatalf("expected every line within 30 columns, got %d: %q", w, line)
		}
		blank := strings.TrimSpace(line) == ""
		if blank && prevBlank {
			t.Fatalf("expected runs of blank lines collapsed: %q", lines)
		}
		prevBlank = blank
	}
	if renderMarkdown("   \n ", 30) != nil {
		t.Fatalf("expected no lines for an empty body")
	}
}

func TestOverviewListsEveryAgentWhenNoProjectIsSelected(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	if m.inOverview() {
		t.Fatalf("the harness selects alpha")
	}

	sendKey(m, "esc")
	if m.activePane != paneProjects {
		t.Fatalf("esc from main should go to Projects")
	}
	if !m.inOverview() || m.selectedProjectName != "" {
		t.Fatalf("esc from main should clear the project selection immediately, got %q", m.selectedProjectName)
	}

	view := viewText(m)
	for _, want := range []string{"agents 3", "history", "● 1 needs you  ● 1 working", "gh#42", "alpha · Editing app.go", "beta · Queued"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected overview to contain %q, got:\n%s", want, view)
		}
	}
	for _, unwanted := range []string{"issues"} {
		if strings.Contains(strings.Split(view, "\n")[0], unwanted) {
			t.Fatalf("overview must not show the %q tab, got:\n%s", unwanted, view)
		}
	}

	sendKey(m, "l")
	if m.activePane != paneMain {
		t.Fatalf("expected l to move from Projects into the agent list")
	}
	sendKey(m, "e")
	if !m.isHistoryTab() || !m.inOverview() {
		t.Fatalf("expected e in the overview to show History without leaving the overview")
	}
	sendKey(m, "e")
	if !m.isAgentsTab() {
		t.Fatalf("expected e on the overview History tab to wrap back to Agents")
	}
	sendKey(m, "d")
	if !strings.Contains(m.toastText, "Select a project") {
		t.Fatalf("expected d in the overview to ask for a project, got %q", m.toastText)
	}

	sendKey(m, "j")
	if m.agentCursor != 1 {
		t.Fatalf("expected j to select the second agent, got cursor %d", m.agentCursor)
	}
	selectAgentByID(t, m, "run-2")
	pumpCmd(m, sendKey(m, "b"))
	if len(daemon.focusedIDs) != 1 || daemon.focusedIDs[0] != "run-2" {
		t.Fatalf("expected b in the overview to jump to run-2, got %v", daemon.focusedIDs)
	}

	m.activePane = paneProjects
	m.projectCursor = 3
	sendKey(m, "enter")
	if m.inOverview() || m.selectedProjectName != "beta" || !strings.Contains(viewText(m), "issues") {
		t.Fatalf("selecting a project should leave the overview for its tabs")
	}
}

func TestStartupShowsTheOverview(t *testing.T) {
	m, _, _, st := newTestHarnessModel(t)
	reopened := newModelWithDeps(m.cfg, st, &fakeRunner{}, &fakeDaemon{}, issues.NewRegistry())
	if !reopened.inOverview() || reopened.projectCursor != 1 {
		t.Fatalf("expected startup in the overview with the cursor on the first project, got selected=%q cursor=%d", reopened.selectedProjectName, reopened.projectCursor)
	}
}

func TestJumpToastConfirmsJumpingToAgentBlock(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	_, _ = m.Update(runFocusedMsg{runID: "run-1"})
	if !strings.Contains(m.toastText, "Jumped to the agent's Rex block for run run-1") || m.toastErr {
		t.Fatalf("expected a jump confirmation toast, got %q err=%v", m.toastText, m.toastErr)
	}
}
