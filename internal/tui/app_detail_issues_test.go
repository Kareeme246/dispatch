package tui

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func TestStaleWhileRevalidateIssuesCache(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.DefaultConfig(tmpDir)
	cfg.OnboardingCompleted = true
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	_, _ = st.UpsertProject(model.Project{Name: "alpha", LocalPath: filepath.Join(tmpDir, "alpha"), Owner: "acme", Repo: "alpha", GitHost: "github.com"})
	_, _ = st.UpsertProject(model.Project{Name: "beta", LocalPath: filepath.Join(tmpDir, "beta"), Owner: "acme", Repo: "beta", GitHost: "github.com"})

	var mu sync.Mutex
	alphaItems := []model.Issue{
		{Source: "github", ID: "42", Title: "First issue", State: "open"},
		{Source: "github", ID: "43", Title: "Second issue", State: "open"},
		{Source: "github", ID: "44", Title: "Third issue", State: "open"},
	}
	betaItems := []model.Issue{
		{Source: "github", ID: "90", Title: "Beta issue", State: "open"},
	}
	var failRefresh bool

	gh := &fakeIssueProvider{
		name:      "github",
		available: true,
		listFn: func(proj model.Project) ([]model.Issue, error) {
			mu.Lock()
			defer mu.Unlock()
			if failRefresh {
				return nil, errors.New("network timeout")
			}
			if proj.Name == "beta" {
				out := make([]model.Issue, len(betaItems))
				copy(out, betaItems)
				return out, nil
			}
			out := make([]model.Issue, len(alphaItems))
			copy(out, alphaItems)
			return out, nil
		},
	}
	reg := issues.NewRegistry(gh)

	m := newModelWithDeps(cfg, st, &fakeRunner{}, &fakeDaemon{}, reg)
	m.width = 120
	m.height = 36
	m.selectProjectByName("alpha")
	m.mainTab = tabIssues

	initCmd := m.loadIssuesCmd()
	if !m.issuesLoading() || len(m.issues) != 0 {
		t.Fatalf("expected initial uncached load to show loading state")
	}
	if !strings.Contains(viewText(m), "Loading issues...") {
		t.Fatalf("expected Loading issues... only when zero cached issues exist")
	}
	pumpCmd(m, initCmd)
	if len(m.issues) != 3 || m.issuesLoading() {
		t.Fatalf("expected 3 issues loaded and loading=false, got len=%d loading=%v", len(m.issues), m.issuesLoading())
	}

	m.activePane = paneMain
	sendKey(m, "j")
	if m.issueCursor != 1 || m.issues[m.issueCursor].ID != "43" {
		t.Fatalf("expected cursor on #43, got idx=%d", m.issueCursor)
	}

	sendKey(m, "e")
	if m.currentTab() != tabHistory {
		t.Fatalf("expected History tab active, got %d", m.currentTab())
	}

	backCmd := sendKey(m, "q")
	if m.currentTab() != tabIssues {
		t.Fatalf("expected Issues tab (1) active, got %d", m.currentTab())
	}
	if len(m.issues) != 3 {
		t.Fatalf("expected cached issues shown immediately before async refresh completes, got %d", len(m.issues))
	}
	if m.issueCursor != 1 || m.issues[m.issueCursor].ID != "43" {
		t.Fatalf("expected cursor preserved on #43 from cache, got idx=%d", m.issueCursor)
	}
	if !m.issuesLoading() {
		t.Fatalf("expected background syncing active while revalidating cache")
	}
	syncingView := viewText(m)
	if !strings.Contains(syncingView, "· syncing") {
		t.Fatalf("expected subtle syncing tag in tab header while refreshing cached list:\n%s", syncingView)
	}
	if strings.Contains(syncingView, "Loading issues...") {
		t.Fatalf("must NEVER replace cached issues with loading spinner:\n%s", syncingView)
	}

	mu.Lock()
	alphaItems = []model.Issue{
		{Source: "github", ID: "41", Title: "Brand new top issue", State: "open"},
		{Source: "github", ID: "42", Title: "First issue", State: "open"},
		{Source: "github", ID: "43", Title: "Second issue", State: "open"},
		{Source: "github", ID: "44", Title: "Third issue", State: "open"},
	}
	mu.Unlock()
	pumpCmd(m, backCmd)

	if len(m.issues) != 4 {
		t.Fatalf("expected refreshed list with 4 issues, got %d", len(m.issues))
	}
	if m.issueCursor != 2 || m.issues[m.issueCursor].ID != "43" {
		t.Fatalf("expected cursor to stay pinned on issue #43 at new index 2, got idx=%d id=%s", m.issueCursor, m.issues[m.issueCursor].ID)
	}
	if m.issuesLoading() {
		t.Fatalf("expected loading false after refresh finishes")
	}

	mu.Lock()
	failRefresh = true
	mu.Unlock()
	refreshCmd := sendKey(m, "r")
	if len(m.issues) != 4 {
		t.Fatalf("expected refresh to keep cached issues visible immediately, got %d", len(m.issues))
	}
	pumpCmd(m, refreshCmd)
	if len(m.issues) != 4 {
		t.Fatalf("expected failed refresh to preserve cached issues instead of wiping list, got %d", len(m.issues))
	}
	if !m.toastErr {
		t.Fatalf("expected error toast on failed background refresh")
	}

	mu.Lock()
	failRefresh = false
	mu.Unlock()
	m.activePane = paneProjects
	sendKey(m, "j")
	betaCmd := sendKey(m, "enter")
	if m.activePane != paneMain {
		t.Fatalf("expected Enter on project to switch focus to paneMain, got %v", m.activePane)
	}
	if len(m.issues) != 0 || !m.issuesLoading() {
		t.Fatalf("expected uncached beta project to show empty loading state, got len=%d loading=%v", len(m.issues), m.issuesLoading())
	}
	pumpCmd(m, betaCmd)
	if len(m.issues) != 1 || m.issues[0].ID != "90" {
		t.Fatalf("expected beta issue #90 loaded, got %+v", m.issues)
	}

	m.activePane = paneProjects
	sendKey(m, "k")
	alphaBackCmd := sendKey(m, "enter")
	if len(m.issues) != 4 || m.issues[m.issueCursor].ID != "43" {
		t.Fatalf("expected switching back to alpha to immediately restore cached issues and #43 selection, got len=%d cursor=%d", len(m.issues), m.issueCursor)
	}
	pumpCmd(m, alphaBackCmd)
}

func TestRunDetailInspectorModal(t *testing.T) {
	m, daemon, _, st := newTestHarnessModel(t)

	runDir := filepath.Join(t.TempDir(), "run-fail-dir")
	if err := st.AppendEvent(runDir, model.RunEvent{
		Timestamp: time.Date(2026, 3, 1, 10, 15, 0, 0, time.UTC),
		RunID:     "run-fail",
		Type:      "run.started",
		Status:    model.RunProvisioning,
		Message:   "Creating worktree for issue 509",
	}); err != nil {
		t.Fatalf("append event 1: %v", err)
	}
	if err := st.AppendEvent(runDir, model.RunEvent{
		Timestamp: time.Date(2026, 3, 1, 10, 15, 5, 0, time.UTC),
		RunID:     "run-fail",
		Type:      "run.failed",
		Status:    model.RunFailed,
		Message:   "git worktree add failed: branch already checked out",
	}); err != nil {
		t.Fatalf("append event 2: %v", err)
	}

	longErr := "worktree setup failed because feature/gh-509 already exists in another directory and could not be checked out cleanly"
	m.runs = []model.Run{
		{
			ID:             "run-fail",
			Project:        "alpha",
			Source:         "github",
			IssueID:        "509",
			IssueTitle:     "Fix worktree collision handling",
			Task:           model.TaskImplement,
			Harness:        "claude",
			Model:          "",
			Effort:         "high",
			RequestedHost:  "auto",
			AssignedHost:   "local",
			Branch:         "feature/gh-509",
			WorktreePath:   "/tmp/wt-509",
			RunDir:         runDir,
			Status:         model.RunFailed,
			StatusMsg:      "worktree error",
			ErrorMsg:       longErr,
			DeliveryMethod: "adversarial",
		},
		{
			ID:           "run-unattached",
			Project:      "alpha",
			Source:       "github",
			IssueID:      "510",
			Harness:      "codex",
			Status:       model.RunQueued,
			StatusMsg:    "Waiting for host headroom",
			RexSessionID: "",
		},
		{
			ID:           "run-active",
			Project:      "alpha",
			Source:       "github",
			IssueID:      "511",
			Harness:      "claude",
			AssignedHost: "local",
			RexSessionID: "sess-511",
			RexBlockID:   "blk-511",
			Status:       model.RunWorking,
			StatusMsg:    "Running tests",
		},
	}

	m.activePane = paneMain
	m.mainTab = tabHistory
	selectAgentByID(t, m, "run-fail")

	sendKey(m, "enter")
	if m.runDetail == nil {
		t.Fatalf("expected Enter on failed run to open runDetailView")
	}
	if len(daemon.focusedIDs) != 0 {
		t.Fatalf("expected FocusRun NOT called for failed run, got %v", daemon.focusedIDs)
	}

	view := viewText(m)
	for _, want := range []string{"gh#509", "alpha", "feature/gh-509", "ERROR", "worktree setup failed", "checked out cleanly", " u  resume", " v  show"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q in runDetailView view:\n%s", want, view)
		}
	}
	if strings.Contains(view, "run-fail") || strings.Contains(view, "/tmp/wt-509") || strings.Contains(view, "debug.jsonl") || strings.Contains(view, "EVENTS (events.jsonl)") {
		t.Fatalf("expected debug fields hidden by default in runDetailView:\n%s", view)
	}
	sendKey(m, "v")
	debugView := viewText(m)
	if !strings.Contains(debugView, "run-fail") || !strings.Contains(debugView, "/tmp/wt-509") || !strings.Contains(debugView, "debug.jsonl") {
		t.Fatalf("expected debug fields visible after pressing v in runDetailView:\n%s", debugView)
	}
	sendKey(m, "v")

	sendKey(m, "j")
	sendKey(m, "k")
	resumeCmd := sendKey(m, "u")
	if m.runDetail != nil {
		t.Fatalf("expected u inside runDetailView to close modal and dispatch resume")
	}
	pumpCmd(m, resumeCmd)
	if len(daemon.resumedIDs) != 1 || daemon.resumedIDs[0] != "run-fail" {
		t.Fatalf("expected ResumeRun called for run-fail from modal, got %v", daemon.resumedIDs)
	}

	m.runs[0].Status = model.RunFailed
	m.runs[0].WorktreePath = "/tmp/wt-509"
	selectAgentByID(t, m, "run-fail")
	sendKey(m, "enter")
	cleanCmd := sendKey(m, "x")
	if m.runDetail != nil {
		t.Fatalf("expected x inside runDetailView to close modal and trigger cleanup")
	}
	pumpCmd(m, cleanCmd)
	if len(daemon.closedCalls()) != 1 || daemon.closedCalls()[0].id != "run-fail" {
		t.Fatalf("expected CloseRun called for run-fail from modal, got %+v", daemon.closedCalls())
	}

	for _, r := range m.liveRuns() {
		if r.ID == "run-fail" {
			t.Fatalf("expected run-fail to stay off the live Agents list after it was cleaned up")
		}
	}
	m.selectMainTab(tabAgents)
	selectAgentByID(t, m, "run-unattached")
	sendKey(m, "enter")
	if m.runDetail == nil || m.runDetail.run.ID != "run-unattached" {
		t.Fatalf("expected Enter on run with empty RexSessionID to open runDetailView")
	}
	sendKey(m, "esc")
	if m.runDetail != nil {
		t.Fatalf("expected esc to close runDetailView")
	}

	selectAgentByID(t, m, "run-active")
	sendKey(m, "i")
	if m.runDetail == nil || m.runDetail.run.ID != "run-active" {
		t.Fatalf("expected i on active run to open runDetailView")
	}
	focusCmd := sendKey(m, "f")
	if m.runDetail != nil {
		t.Fatalf("expected f inside runDetailView to close modal and focus Rex")
	}
	pumpCmd(m, focusCmd)
	if len(daemon.focusedIDs) != 1 || daemon.focusedIDs[0] != "run-active" {
		t.Fatalf("expected FocusRun called for run-active via modal f, got %v", daemon.focusedIDs)
	}

	daemon.focusErr = errors.New("rex session sess-511 not found")
	errFocusCmd := sendKey(m, "enter")
	pumpCmd(m, errFocusCmd)
	if m.runDetail == nil {
		t.Fatalf("expected failed FocusRun to open runDetailView with error details")
	}
	errView := viewText(m)
	if !strings.Contains(errView, "rex session sess-511 not found") {
		t.Fatalf("expected focus error visible in runDetailView:\n%s", errView)
	}
	sendKey(m, "esc")
	if m.runDetail != nil {
		t.Fatalf("expected esc to close runDetailView")
	}
}

func TestIssueDetailModalAndDispatchShortcut(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabIssues
	m.issueCursor = 0

	detailCmd := sendKey(m, "I")
	if m.issueDetail == nil {
		t.Fatalf("expected Shift+I on issue to open issueDetailView")
	}
	if m.wizard != nil {
		t.Fatalf("expected Shift+I on issue NOT to open dispatch wizard directly")
	}
	if !m.issueDetail.loading {
		t.Fatalf("expected uncached issue detail modal to load full detail asynchronously")
	}
	loadingView := viewText(m)
	if !strings.Contains(loadingView, "#42") || !strings.Contains(loadingView, "Implement TUI dashboard") || !strings.Contains(loadingView, "Loading full issue details...") {
		t.Fatalf("expected summary shown immediately while fetching full issue detail:\n%s", loadingView)
	}

	pumpCmd(m, detailCmd)
	if m.issueDetail.loading {
		t.Fatalf("expected loading cleared after async Get completes")
	}
	loadedView := viewText(m)
	for _, want := range []string{
		"#42 · GitHub",
		"Implement TUI dashboard",
		"open",
		"alice · 2h ago",
		" ui ",
		" p1 ",
		"github.com/acme/alpha/issues/42",
		"◆ DESCRIPTION",
		"2-column workspace TUI",
		"◆ COMMENTS (2)",
		"◉ bob",
		"keep Agents and Issues on separate tabs",
		"◉ carol",
		"pressing d launches",
		"d dispatch",
	} {
		if !strings.Contains(loadedView, want) {
			t.Fatalf("expected %q in expanded issueDetailView view:\n%s", want, loadedView)
		}
	}

	sendKey(m, "j")
	sendKey(m, "k")
	sendKey(m, "d")
	if m.issueDetail != nil {
		t.Fatalf("expected d inside issueDetailView to close detail modal")
	}
	if m.wizard == nil {
		t.Fatalf("expected d inside issueDetailView to open Dispatch Wizard")
	}
	if m.wizard.issue.ID != "42" {
		t.Fatalf("expected dispatch wizard opened for issue #42, got %q", m.wizard.issue.ID)
	}
	sendKey(m, "esc")
	if m.wizard != nil {
		t.Fatalf("expected esc to close wizard")
	}

	sendKey(m, "enter")
	if m.wizard == nil || m.wizard.issue.ID != "42" {
		t.Fatalf("expected Enter on highlighted issue to open Dispatch Wizard directly")
	}
	sendKey(m, "esc")

	sendKey(m, "I")
	if m.issueDetail == nil {
		t.Fatalf("expected cached Shift+I on issue to reopen issueDetailView")
	}
	if m.issueDetail.loading {
		t.Fatalf("expected cached issue detail to display immediately without re-fetching")
	}
	sendKey(m, "esc")
	if m.issueDetail != nil {
		t.Fatalf("expected esc to close issueDetailView")
	}
}

func TestInfoShortcutOnProjectAgentAndIssue(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.runs[0].RunDir = "/tmp/run-1-dir"

	m.activePane = paneProjects
	m.projectCursor = 1
	sendKey(m, "i")
	if m.projectInfo == nil {
		t.Fatalf("expected i on highlighted project to open projectInfoView")
	}
	projView := viewText(m)
	for _, want := range []string{
		"project · alpha",
		"acme/alpha",
		"github.com",
		"git@github.com:acme/alpha.git",
		"mac-studio",
		"/srv/projects/alpha",
		"2 active · 0 queued · 2 total",
	} {
		if !strings.Contains(projView, want) {
			t.Fatalf("expected %q in projectInfoView view:\n%s", want, projView)
		}
	}
	sendKey(m, "esc")
	if m.projectInfo != nil {
		t.Fatalf("expected Esc to close projectInfoView")
	}

	m.activePane = paneMain
	m.mainTab = tabAgents
	selectAgentByID(t, m, "run-1")
	sendKey(m, "i")
	if m.runDetail == nil || m.runDetail.run.ID != "run-1" {
		t.Fatalf("expected i on highlighted agent to open runDetailView")
	}
	runView := viewText(m)
	if strings.Contains(runView, "debug.jsonl") || strings.Contains(runView, "EVENTS (events.jsonl)") {
		t.Fatalf("expected debug.jsonl hidden by default and no events section in runDetailView:\n%s", runView)
	}
	sendKey(m, "v")
	if !strings.Contains(viewText(m), "debug.jsonl") {
		t.Fatalf("expected debug.jsonl visible after pressing v in runDetailView:\n%s", viewText(m))
	}
	sendKey(m, "esc")
	if m.runDetail != nil {
		t.Fatalf("expected esc to close runDetailView")
	}

	m.activePane = paneMain
	m.mainTab = tabIssues
	m.issueCursor = 0
	cmd := sendKey(m, "i")
	pumpCmd(m, cmd)
	if m.issueDetail == nil || m.issueDetail.issue.ID != "42" {
		t.Fatalf("expected i on highlighted issue to open issueDetailView")
	}
	sendKey(m, "esc")
	if m.issueDetail != nil {
		t.Fatalf("expected esc to close issueDetailView")
	}
}

func TestFocusViewsRenderInWorkspaceTabWithoutMouseCapture(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 36
	m.activePane = paneMain
	m.mainTab = tabIssues
	pumpCmd(m, m.loadIssuesCmd())
	if m.View().MouseMode != tea.MouseModeNone {
		t.Fatalf("expected no mouse capture so the terminal can select text")
	}

	sendKey(m, "I")
	if m.issueDetail == nil {
		t.Fatalf("expected Shift+I on issue to open the issue focus view")
	}
	if m.View().MouseMode != tea.MouseModeNone {
		t.Fatalf("expected no mouse capture in focus views")
	}
	view := viewText(m)
	lines := strings.Split(view, "\n")
	if len(lines) != m.height {
		t.Fatalf("expected exact height %d, got %d:\n%s", m.height, len(lines), view)
	}
	top := lines[0]
	for _, want := range []string{"projects", "agents", "issues", "Issue gh#42"} {
		if !strings.Contains(top, want) {
			t.Fatalf("expected focus view inside the two-column layout with %q on the tab line, got %q", want, top)
		}
	}
	if !strings.Contains(view, "alpha") || !strings.Contains(view, "◆ DESCRIPTION") {
		t.Fatalf("expected projects sidebar and issue body side by side:\n%s", view)
	}

	sendKey(m, "esc")
	if m.hasFocusView() {
		t.Fatalf("expected esc to return to the issue list")
	}
	if m.currentTab() != tabIssues {
		t.Fatalf("expected esc to stay on the issues tab, got %d", m.currentTab())
	}

	sendKey(m, "I")
	sendKey(m, "e")
	if m.hasFocusView() {
		t.Fatalf("expected e tab navigation to leave the focus view")
	}
	if m.currentTab() != tabHistory {
		t.Fatalf("expected e to move to the next tab after leaving the focus view, got %d", m.currentTab())
	}

	m.activePane = paneProjects
	sendKey(m, "i")
	if m.projectInfo == nil || m.activePane != paneMain {
		t.Fatalf("expected i on a project to show project info in the workspace pane and focus it")
	}
	if !strings.Contains(strings.Split(viewText(m), "\n")[0], "Project alpha") {
		t.Fatalf("expected project breadcrumb on the tab line")
	}
	sendKey(m, "?")
	if !m.showHelp || m.projectInfo == nil {
		t.Fatalf("expected global ? to open help without closing the focus view")
	}
}

func TestIssuesTabMergesEverySourceWithBadges(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	tracker := &fakeIssueProvider{
		name:      "tracker",
		available: true,
		items: []model.Issue{
			{ID: "T-9", Title: "Tracker sourced issue", State: "open"},
		},
	}
	m.issueProviders = append(m.issueProviders, tracker)
	m.activePane = paneMain
	m.mainTab = tabAgents
	pumpCmd(m, sendKey(m, "e"))

	if len(m.issues) != 4 {
		t.Fatalf("expected issues from both sources merged into one list, got %d", len(m.issues))
	}
	view := viewText(m)
	if strings.Contains(view, "GitHub + Tracker") || strings.Contains(view, "· GitHub") {
		t.Fatalf("expected no source names in the tab header; sources become tabs later:\n%s", view)
	}
	for _, want := range []string{"issues", "gh#42", "tracker#T-9", "Tracker sourced issue"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q on the merged Issues tab:\n%s", want, view)
		}
	}
	sendKey(m, "G")
	if m.issues[m.issueCursor].Source != "tracker" {
		t.Fatalf("expected the merged list to carry each issue's source, got %+v", m.issues[m.issueCursor])
	}
}
