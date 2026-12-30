package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	xansi "github.com/charmbracelet/x/ansi"
)

func TestHistoryRowsShareTwoLineLayoutAndUseFullHeight(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	finished := time.Now().Add(-time.Hour)
	run := model.Run{
		ID: "run-hist", Project: "alpha", Source: "github", IssueID: "77",
		IssueTitle: "History row title", Status: model.RunFinished,
		StatusMsg: "delivered: PR #77 merged", PRNumber: 77, PRState: "merged",
		FinishedAt: &finished, WorktreePath: "/tmp/wt",
	}
	m.runs = []model.Run{run}
	m.activePane = paneMain
	m.mainTab = tabHistory

	projectFlat := mainPaneFlat(m)
	for _, want := range []string{"History row title", "gh#77", "PR #77", "merged", "delivered: PR #77 merged"} {
		if !strings.Contains(projectFlat, want) {
			t.Fatalf("expected %q in project History row:\n%s", want, mainPaneFlat(m))
		}
	}

	m.clearProjectSelection()
	overviewFlat := mainPaneFlat(m)
	for _, want := range []string{"History row title", "PR #77", "alpha · delivered: PR #77 merged"} {
		if !strings.Contains(overviewFlat, want) {
			t.Fatalf("expected %q in overview History row:\n%s", want, mainPaneFlat(m))
		}
	}

	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	lay := m.computeLayout()
	wantRows := maxInt(2, lay.paneInnerH-3)
	if lay.agentsListRows != wantRows {
		t.Fatalf("overview History got %d rows, want full height %d", lay.agentsListRows, wantRows)
	}

	var runs []model.Run
	for i := 0; i < 8; i++ {
		at := time.Now().Add(-time.Duration(i+1) * time.Minute)
		runs = append(runs, model.Run{
			ID:         "run-h-" + string(rune('a'+i)),
			Project:    "alpha",
			Source:     "github",
			IssueID:    "10" + string(rune('0'+i)),
			IssueTitle: "History title " + string(rune('a'+i)),
			Status:     model.RunFinished,
			StatusMsg:  "done",
			FinishedAt: &at,
		})
	}
	m.runs = runs
	m.agentCursor, m.agentOffset = 0, 0
	view := mainPaneFlat(m)
	if !strings.Contains(view, "History title h") {
		t.Fatalf("expected later history rows within full-height list:\n%s", view)
	}
}

func TestDaemonOfflineTagStaysVisibleAtAllTestedWidths(t *testing.T) {
	for _, width := range []int{60, 80, 100, 109} {
		m, _, _, _ := newTestHarnessModel(t)
		m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		m.activePane = paneMain
		m.mainTab = tabAgents
		m.daemonOnline = false
		view := viewText(m)
		first := strings.TrimRight(strings.Split(view, "\n")[1], " ")
		if width < 90 {
			if !strings.HasSuffix(first, "⊘ offline") {
				t.Fatalf("width %d: expected right-aligned compact offline tag, got %q", width, first)
			}
		} else if !strings.HasSuffix(first, "daemon offline (reconnecting...)") {
			t.Fatalf("width %d: expected right-aligned full offline tag, got %q", width, first)
		}
		if strings.Contains(first, "daemo…") {
			t.Fatalf("width %d: offline tag clipped: %q", width, first)
		}
		for _, line := range strings.Split(view, "\n") {
			if lipgloss.Width(line) > width {
				t.Fatalf("width %d: line overflowed %d: %q", width, lipgloss.Width(line), line)
			}
		}

		run := m.visibleRuns()[0]
		run.IssueID = strings.Repeat("9", 60)
		m.openRunDetail(run, "")
		detailView := viewText(m)
		detailFirst := strings.TrimRight(strings.Split(detailView, "\n")[1], " ")
		if !strings.Contains(detailFirst, "offline") || (width < 90 && !strings.HasSuffix(detailFirst, "⊘ offline")) {
			t.Fatalf("width %d: offline tag vanished or not right-aligned in run detail: %q", width, detailFirst)
		}
	}
}

func TestOfflineTagFitsInInboxOpenAndNarrowBuilder(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	m.activePane = paneMain
	m.mainTab = tabAgents
	m.daemonOnline = false
	view := viewText(m)
	if !strings.Contains(view, "offline") {
		t.Fatalf("expected offline tag with inbox open:\n%s", view)
	}
	if !strings.Contains(view, "Tab to answer") && !strings.Contains(view, "NEEDS YOU") {
		t.Fatalf("expected inbox to stay open at width 160:\n%s", view)
	}

	header := fitWorkspaceHeader(m.styles, 40, m.daemonStatusTag(40), false, "", false, func(leftBudget int) string {
		return lipgloss.NewStyle().MaxWidth(leftBudget).Render("agents 2 issues history long crumb")
	})
	plain := strings.TrimRight(xansi.Strip(header), " ")
	if !strings.HasSuffix(plain, "⊘ offline") {
		t.Fatalf("expected compact right-aligned offline tag, got %q", plain)
	}
	if lipgloss.Width(header) > 40 {
		t.Fatalf("header overflowed 40 columns: %q", plain)
	}
}

func TestConnectingStateAndResourceErrHonesty(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	cfg.OnboardingCompleted = true
	m := newModelWithDeps(cfg, nil, nil, &fakeDaemon{}, issues.NewRegistry())
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	view := viewText(m)
	if strings.Contains(view, "offline") {
		t.Fatalf("startup must not flash offline before first failure:\n%s", view)
	}
	if !strings.Contains(view, "connecting") {
		t.Fatalf("expected connecting state before first attempt result:\n%s", view)
	}
	m.Update(snapshotLoadedMsg{err: errors.New("daemon snapshot refused")})
	view = viewText(m)
	if !strings.Contains(view, "offline") || !strings.Contains(mainPaneFlat(m), "daemon snapshot refused") {
		t.Fatalf("expected offline tag and concise resource warning:\n%s", view)
	}

	harness, _, _, _ := newTestHarnessModel(t)
	harness.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	harness.activePane = paneMain
	harness.mainTab = tabAgents
	harness.resourceErr = "resource-monitor-axi failed"
	if flat := mainPaneFlat(harness); !strings.Contains(flat, "resource-monitor-axi failed") {
		t.Fatalf("expected resourceErr warning in header, got %q", flat)
	}
	harness.daemonOnline = false
	staleView := viewText(harness)
	if !strings.Contains(staleView, "stale") || !strings.Contains(staleView, "metrics stale") {
		t.Fatalf("expected host metrics marked stale offline:\n%s", staleView)
	}
	harness.daemonOnline = true
	if strings.Contains(viewText(harness), "metrics stale") {
		t.Fatalf("host metrics must not be stale while online")
	}
}

func TestTabFromOtherTabsJumpsToNeededAgentWithoutFalseToast(t *testing.T) {
	for _, tab := range []mainTab{tabIssues, tabHistory} {
		m, _, _, _ := newTestHarnessModel(t)
		m.activePane = paneMain
		m.mainTab = tab
		m.toastText = ""
		sendKey(m, "tab")
		if !m.isAgentsTab() || !m.inboxFocused() {
			t.Fatalf("tab from %v did not focus inbox (tab=%v focused=%v)", tab, m.currentTab(), m.inboxFocused())
		}
		if strings.Contains(m.toastText, "No agent needs you") {
			t.Fatalf("tab from %v showed false empty-inbox toast: %q", tab, m.toastText)
		}
	}

	m, _, _, _ := newTestHarnessModel(t)
	m.runs = []model.Run{{ID: "run-working", Project: "alpha", Status: model.RunWorking}}
	m.activePane = paneMain
	m.mainTab = tabAgents
	m.toastText = ""
	sendKey(m, "tab")
	if !strings.Contains(m.toastText, "No agent needs you right now") {
		t.Fatalf("expected empty inbox toast when no agent needs you, got %q", m.toastText)
	}
}

func TestResourceErrAdjustsListViewportAndScrollClamping(t *testing.T) {
	t.Run("history tab scrolls 11th run into view at height 25 with resourceErr", func(t *testing.T) {
		m, _, _, _ := newTestHarnessModel(t)
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 25})
		m.activePane = paneMain
		m.mainTab = tabHistory
		m.resourceErr = "daemon snapshot failed"

		var runs []model.Run
		for i := 0; i < 12; i++ {
			at := time.Now().Add(-time.Duration(i+1) * time.Minute)
			runs = append(runs, model.Run{
				ID:         "run-hist-" + string(rune('a'+i)),
				Project:    "alpha",
				Source:     "github",
				IssueID:    "1" + string(rune('0'+i)),
				IssueTitle: "History run " + string(rune('A'+i)),
				Status:     model.RunFinished,
				StatusMsg:  "done",
				FinishedAt: &at,
			})
		}
		m.runs = runs
		m.agentCursor = 10
		m.agentOffset = 0
		m.clampAgentCursor()

		if m.agentOffset == 0 {
			t.Fatalf("expected agentOffset > 0 when selecting 11th run with 10 visible history rows")
		}
		if flat := mainPaneFlat(m); !strings.Contains(flat, "History run K") {
			t.Fatalf("expected selected 11th history run visible in main pane:\n%s", flat)
		}

		m.clearProjectSelection()
		m.agentCursor = 10
		m.agentOffset = 0
		m.clampAgentCursor()
		if flat := mainPaneFlat(m); !strings.Contains(flat, "History run K") {
			t.Fatalf("expected selected 11th overview history run visible in main pane:\n%s", flat)
		}
	})

	t.Run("agents tab scrolls bottom run into view with resourceErr", func(t *testing.T) {
		m, _, _, _ := newTestHarnessModel(t)
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 25})
		m.activePane = paneMain
		m.mainTab = tabAgents
		m.resourceErr = "resource monitor unreachable"

		var runs []model.Run
		for i := 0; i < 12; i++ {
			runs = append(runs, model.Run{
				ID:         "run-work-" + string(rune('a'+i)),
				Project:    "alpha",
				Source:     "github",
				IssueID:    "2" + string(rune('0'+i)),
				IssueTitle: "Working agent " + string(rune('A'+i)),
				Status:     model.RunWorking,
				StatusMsg:  "implementing",
			})
		}
		m.runs = runs
		m.agentCursor = len(runs) - 1
		m.agentOffset = 0
		m.clampAgentCursor()

		if flat := mainPaneFlat(m); !strings.Contains(flat, "Working agent L") {
			t.Fatalf("expected bottom agent visible with resourceErr banner:\n%s", flat)
		}
	})

	t.Run("issues tab keeps selected row and preview unclipped with resourceErr", func(t *testing.T) {
		var items []model.Issue
		for i := 0; i < 18; i++ {
			items = append(items, model.Issue{
				Source: "github",
				ID:     string(rune('A' + i)),
				Title:  "Issue item " + string(rune('A'+i)),
				State:  "open",
			})
		}
		gh := &fakeIssueProvider{name: "github", available: true, items: items}
		m := newIssueStateModel(t, gh)
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 25})
		m.issuesCache[issuesCacheKey("alpha", "github")] = items
		m.rebuildIssueList()
		m.resourceErr = "resource monitor failed on remote host"

		m.issueCursor = 13
		m.issueOffset = 0
		m.clampIssueCursor()
		key := issueDetailKey("alpha", "github", "N")
		m.issueDetailCache[key] = &model.IssueDetail{
			Issue: items[13],
			Body:  "Unique preview sentinel body",
		}

		main := xansi.Strip(m.renderMainPane(m.computeLayout()))
		flat := flatText(main)
		if !strings.Contains(flat, "Issue item N") {
			t.Fatalf("expected selected issue visible in list with resourceErr:\n%s", main)
		}
		if !strings.Contains(flat, "Unique preview sentinel body") {
			t.Fatalf("expected issue preview unclipped with resourceErr:\n%s", main)
		}
	})
}
