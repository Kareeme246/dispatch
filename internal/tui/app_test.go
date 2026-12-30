package tui

import (
	"context"
	"fmt"
	"image/color"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	xansi "github.com/charmbracelet/x/ansi"
)

type fakeRunner struct {
	mu       sync.Mutex
	paths    map[string]string
	runFn    func(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error)
	commands []string
}

func (f *fakeRunner) Run(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	f.commands = append(f.commands, name+" "+strings.Join(args, " "))
	fn := f.runFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, dir, name, args...)
	}
	return nil, nil, nil
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.paths[file]; ok {
		return p, nil
	}
	return "", context.DeadlineExceeded
}

type fakeDaemon struct {
	mu           sync.Mutex
	snapshot     ipc.StateSnapshot
	startedReqs  []model.DispatchRequest
	focusedIDs   []string
	cancelledIDs []string
	cleanedIDs   []string
	resumedIDs   []string
	session      *fakeSessionState
	subCh        chan ipc.Event
	startErr     error
	focusErr     error
}

func (d *fakeDaemon) Snapshot(_ context.Context) (ipc.StateSnapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.snapshot, nil
}

func (d *fakeDaemon) StartRun(_ context.Context, req model.DispatchRequest) (model.Run, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.startedReqs = append(d.startedReqs, req)
	if d.startErr != nil {
		return model.Run{}, d.startErr
	}
	return model.Run{
		ID:             "run-100",
		Project:        req.Project,
		Source:         req.Source,
		IssueID:        req.IssueID,
		IssueTitle:     req.IssueTitle,
		Task:           req.Task,
		DesignHook:     req.DesignHook,
		Harness:        req.Harness,
		Model:          req.Model,
		Effort:         req.Effort,
		Subagents:      req.Subagents,
		Context:        req.Context,
		RequestedHost:  req.TargetHost,
		AssignedHost:   "local",
		Priority:       req.Priority,
		DeliveryMethod: req.DeliveryMethod,
		Status:         model.RunWorking,
		StatusMsg:      "Starting agent",
	}, nil
}

func (d *fakeDaemon) FocusRun(_ context.Context, id, _ string) (ipc.FocusRunResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.focusedIDs = append(d.focusedIDs, id)
	return ipc.FocusRunResult{}, d.focusErr
}

func (d *fakeDaemon) CancelRun(_ context.Context, id string) (model.Run, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cancelledIDs = append(d.cancelledIDs, id)
	return model.Run{ID: id, Project: "alpha", Status: model.RunCancelled, StatusMsg: "cancelled"}, nil
}

func (d *fakeDaemon) CleanupRun(_ context.Context, id string) (model.Run, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cleanedIDs = append(d.cleanedIDs, id)
	return model.Run{ID: id, Project: "alpha", Status: model.RunFinished, StatusMsg: "cleaned"}, nil
}

func (d *fakeDaemon) ResumeRun(_ context.Context, id string) (model.Run, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.resumedIDs = append(d.resumedIDs, id)
	return model.Run{ID: id, Project: "alpha", Status: model.RunWorking, StatusMsg: "resumed in preserved worktree"}, nil
}

func (d *fakeDaemon) Subscribe(_ context.Context) (<-chan ipc.Event, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.subCh == nil {
		d.subCh = make(chan ipc.Event, 8)
	}
	return d.subCh, nil
}

func (d *fakeDaemon) Tick(_ context.Context) error {
	return nil
}

type fakeIssueProvider struct {
	mu        sync.Mutex
	name      string
	available bool
	note      string
	items     []model.Issue
	listErr   error
	listFn    func(proj model.Project) ([]model.Issue, error)
	details   map[string]*model.IssueDetail
}

func (p *fakeIssueProvider) Name() string {
	return p.name
}

func (p *fakeIssueProvider) Available() bool {
	return p.available
}

func (p *fakeIssueProvider) StatusNote() string {
	return p.note
}

func (p *fakeIssueProvider) List(_ context.Context, proj model.Project, _ string, _ int) ([]model.Issue, error) {
	p.mu.Lock()
	fn := p.listFn
	err := p.listErr
	items := make([]model.Issue, len(p.items))
	copy(items, p.items)
	p.mu.Unlock()
	if fn != nil {
		return fn(proj)
	}
	if err != nil {
		return nil, err
	}
	return items, nil
}

func (p *fakeIssueProvider) Get(_ context.Context, _ model.Project, id string) (*model.IssueDetail, error) {
	if p.details != nil {
		if d, ok := p.details[id]; ok {
			return d, nil
		}
	}
	return &model.IssueDetail{
		Issue: model.Issue{Source: p.name, ID: id, Title: "Detail " + id},
		Body:  "Detailed issue body for " + id,
	}, nil
}

func newTestHarnessModel(t *testing.T) (*Model, *fakeDaemon, *fakeRunner, *store.Store) {
	t.Helper()
	tmpDir := t.TempDir()
	cfg := config.DefaultConfig(tmpDir)
	cfg.OnboardingCompleted = true
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})

	_, err = st.UpsertProject(model.Project{
		Name:      "alpha",
		LocalPath: filepath.Join(tmpDir, "alpha"),
		RemoteURL: "git@github.com:acme/alpha.git",
		Owner:     "acme",
		Repo:      "alpha",
		GitHost:   "github.com",
		HostPaths: map[string]string{
			"mac-studio": "/srv/projects/alpha",
		},
	})
	if err != nil {
		t.Fatalf("upsert alpha: %v", err)
	}
	_, err = st.UpsertProject(model.Project{
		Name:      "beta",
		LocalPath: filepath.Join(tmpDir, "beta"),
		Owner:     "acme",
		Repo:      "beta",
		GitHost:   "github.com",
	})
	if err != nil {
		t.Fatalf("upsert beta: %v", err)
	}

	runner := &fakeRunner{
		paths: map[string]string{
			"claude": "/usr/local/bin/claude",
			"agy":    "/usr/local/bin/agy",
			"codex":  "/usr/local/bin/codex",
		},
	}

	daemon := &fakeDaemon{
		snapshot: ipc.StateSnapshot{
			Daemon: model.DaemonStatus{Running: true, ActiveRuns: 2, QueuedRuns: 1},
			Hosts: []model.HostMetrics{
				{Alias: "local", Host: "local", IsLocal: true, Verdict: "free", CPUPct: 18, MemPct: 45, ActiveRuns: 1},
				{Alias: "mac-studio", Host: "mac-studio.ts.net", Verdict: "busy", CPUPct: 62, MemPct: 71, ActiveRuns: 1},
			},
			Runs: []model.Run{
				{ID: "run-1", Project: "alpha", Source: "github", IssueID: "42", Harness: "claude", Model: "opus", AssignedHost: "local", RexSessionID: "sess-1", Status: model.RunWorking, StatusMsg: "Editing app.go"},
				{ID: "run-2", Project: "alpha", Source: "github", IssueID: "43", Harness: "agy", Model: "gemini-3-pro", AssignedHost: "mac-studio", RexSessionID: "sess-2", Status: model.RunBlocked, StatusMsg: "Waiting for plan approval"},
				{ID: "run-3", Project: "beta", Source: "github", IssueID: "99", Harness: "codex", Model: "gpt-5.4", Priority: model.PriorityCritical, Status: model.RunQueued, StatusMsg: "Queued"},
			},
		},
	}

	gh := &fakeIssueProvider{
		name:      "github",
		available: true,
		note:      "GitHub issues via gh-axi",
		items: []model.Issue{
			{Source: "github", ID: "42", Title: "Implement TUI dashboard", State: "open", Author: "alice", Created: "2h ago", Labels: []string{"ui", "p1"}, URL: "https://github.com/acme/alpha/issues/42"},
			{Source: "github", ID: "43", Title: "Add host headroom panel", State: "open", Author: "bob", Created: "1d ago", URL: "https://github.com/acme/alpha/issues/43"},
			{Source: "github", ID: "44", Title: "Support mouse scroll", State: "open", Author: "carol", Created: "3d ago", URL: "https://github.com/acme/alpha/issues/44"},
		},
		details: map[string]*model.IssueDetail{
			"42": {
				Issue: model.Issue{Source: "github", ID: "42", Title: "Implement TUI dashboard", State: "open", Author: "alice", Created: "2h ago", Labels: []string{"ui", "p1"}, URL: "https://github.com/acme/alpha/issues/42"},
				Body:  "Build a clean 2-column workspace TUI with unified tabs and single focus highlight.",
				Comments: []model.IssueComment{
					{Author: "bob", Created: "1h ago", Body: "Looks great - let us keep Agents and Issues on separate tabs."},
					{Author: "carol", Created: "30m ago", Body: "Make sure pressing d launches the Horizontal Chain Dispatch Wizard."},
				},
			},
		},
	}
	reg := issues.NewRegistry(gh)

	m := newModelWithDeps(cfg, st, runner, daemon, reg)
	m.servers.launcher = &fakeLauncher{}
	m.harnessReg.SetHomeDir(tmpDir)
	m.harnesses = m.harnessReg.DetectLocal(context.Background())
	m.width = 120
	m.height = 36
	m.applySnapshot(&daemon.snapshot)
	m.selectProjectByName("alpha")
	m.issuesCache[issuesCacheKey("alpha", "github")] = append([]model.Issue(nil), gh.items...)
	m.rebuildIssueList()
	return m, daemon, runner, st
}

func keyPress(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case " ", "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	}
	runes := []rune(s)
	if len(runes) == 1 {
		return tea.KeyPressMsg{Code: runes[0], Text: s}
	}
	return tea.KeyPressMsg{Code: tea.KeyExtended, Text: s}
}

func sendKey(m *Model, s string) tea.Cmd {
	_, cmd := m.Update(keyPress(s))
	return cmd
}

func pickNth(m *Model, n int) tea.Cmd {
	for range 20 {
		sendKey(m, "k")
	}
	for range n - 1 {
		sendKey(m, "j")
	}
	return sendKey(m, "enter")
}

func viewText(m *Model) string {
	return xansi.Strip(m.View().Content)
}

func bgSequence(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("48;2;%d;%d;%dm", r>>8, g>>8, b>>8)
}

func withoutCaps(m *Model, text string) string {
	before, after, _ := strings.Cut(m.styles.keyCap.Render("Z"), "Z")
	return regexp.MustCompile(regexp.QuoteMeta(before)+"[^\x1b]{1,8}"+regexp.QuoteMeta(after)).ReplaceAllString(text, "")
}

func viewRaw(m *Model) string {
	return m.View().Content
}

func pumpCmd(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if msg == nil {
		return
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			pumpCmd(m, c)
		}
		return
	}
	_, next := m.Update(msg)
	if next != nil {
		_ = next()
	}
}

func selectAgentByID(t *testing.T, m *Model, id string) {
	t.Helper()
	for i, r := range m.visibleRuns() {
		if r.ID == id {
			m.agentCursor = i
			return
		}
	}
	t.Fatalf("run %s is not in the live Agents list", id)
}

func TestKeyboardNavigationAndTabs(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)

	if m.activePane != paneProjects {
		t.Fatalf("expected initial paneProjects, got %v", m.activePane)
	}
	if m.currentTab() != tabAgents {
		t.Fatalf("expected initial mainTabIdx 0 (Agents), got %d", m.currentTab())
	}

	if strings.Contains(viewRaw(m), m.styles.tabActive.Render(m.agentsTabLabel())) {
		t.Fatalf("expected no workspace tab selected while the sidebar is focused")
	}
	pumpCmd(m, sendKey(m, "l"))
	if m.activePane != paneMain {
		t.Fatalf("expected l on a project to focus the workspace, got %v", m.activePane)
	}
	sendKey(m, "h")
	if m.activePane != paneProjects || m.projectCursor != 1 {
		t.Fatalf("expected h to return to Projects sidebar, got pane=%v cursor=%d", m.activePane, m.projectCursor)
	}
	pumpCmd(m, sendKey(m, "enter"))
	if m.activePane != paneMain {
		t.Fatalf("expected Enter on a project to drill into its workspace, got %v", m.activePane)
	}
	if !strings.Contains(viewRaw(m), m.styles.tabActive.Render(m.agentsTabLabel())) {
		t.Fatalf("expected the Agents tab selected once inside the workspace")
	}
	sendKey(m, "esc")
	if m.activePane != paneProjects || m.projectCursor != 1 {
		t.Fatalf("expected Esc to go back up to Projects on the selected project, got pane=%v cursor=%d", m.activePane, m.projectCursor)
	}
	pumpCmd(m, sendKey(m, "enter"))

	sendKey(m, "j")
	if m.agentCursor != 1 {
		t.Fatalf("expected agentCursor 1 after j, got %d", m.agentCursor)
	}
	sendKey(m, "k")
	if m.agentCursor != 0 {
		t.Fatalf("expected agentCursor 0 after k, got %d", m.agentCursor)
	}

	ghCmd := sendKey(m, "e")
	if m.currentTab() != tabIssues {
		t.Fatalf("expected Issues tab (1) after e from Agents, got %d", m.currentTab())
	}
	pumpCmd(m, ghCmd)
	sendKey(m, "G")
	if m.issueCursor != 2 {
		t.Fatalf("expected issueCursor 2 after G, got %d", m.issueCursor)
	}
	sendKey(m, "g")
	if m.issueCursor != 0 {
		t.Fatalf("expected issueCursor 0 after g, got %d", m.issueCursor)
	}

	cmd := sendKey(m, "e")
	if m.currentTab() != tabHistory {
		t.Fatalf("expected e from Issues to move to History, got %d", m.currentTab())
	}
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatalf("e should not quit")
		}
	}
	sendKey(m, "e")
	if m.currentTab() != tabAgents {
		t.Fatalf("expected e from History to wrap to Agents, got %d", m.currentTab())
	}
	sendKey(m, "q")
	if m.currentTab() != tabHistory {
		t.Fatalf("expected q from Agents to wrap to History, got %d", m.currentTab())
	}
	cmd = sendKey(m, "q")
	if m.quitting || m.currentTab() != tabIssues {
		t.Fatalf("expected Issues tab (1) after q without quitting, got tab=%d quitting=%v", m.currentTab(), m.quitting)
	}
	pumpCmd(m, cmd)
	if len(m.issues) != 3 {
		t.Fatalf("expected 3 issues loaded after switching back to Issues, got %d", len(m.issues))
	}
	for _, key := range []string{"1", "2", "3"} {
		sendKey(m, key)
	}
	if m.currentTab() != tabIssues || m.issueCursor != 0 || m.hasOpenModal() {
		t.Fatalf("expected digits to do nothing, got tab %d", m.currentTab())
	}
	sendKey(m, "q")
	if m.currentTab() != tabAgents {
		t.Fatalf("expected Agents tab (0) after q from Issues, got %d", m.currentTab())
	}

	sendKey(m, "f")
	if m.filterAgentsByProject || len(m.visibleRuns()) != 3 {
		t.Fatalf("expected all 3 runs visible with filter off, got filter=%v len=%d", m.filterAgentsByProject, len(m.visibleRuns()))
	}
	if !strings.Contains(viewText(m), " f  this project") {
		t.Fatalf("expected the filter key to offer the way back to this project")
	}
	selectAgentByID(t, m, "run-1")
	pumpCmd(m, sendKey(m, "enter"))
	if len(daemon.focusedIDs) != 1 || daemon.focusedIDs[0] != "run-1" {
		t.Fatalf("expected FocusRun called for run-1, got %v", daemon.focusedIDs)
	}

	quitCmd := sendKey(m, "ctrl+c")
	if !m.quitting || quitCmd == nil {
		t.Fatalf("ctrl+c should set quitting and return tea.Quit")
	}
	if _, ok := quitCmd().(tea.QuitMsg); !ok {
		t.Fatalf("expected tea.QuitMsg from ctrl+c")
	}
}

func TestStatusRenderingColorsAndUnnumberedIssues(t *testing.T) {

	blockedIcon := renderStatusIcon(model.RunBlocked, "⠋")
	if !strings.Contains(blockedIcon, "●") {
		t.Fatalf("expected solid dot for blocked, got %q", blockedIcon)
	}
	theme := KanagawaTheme()
	if statusColorHex(model.RunBlocked) != theme.Yellow || !strings.Contains(blockedIcon, "192;163;110") {
		t.Fatalf("expected blocked status to use Kanagawa yellow %s, got %q", theme.Yellow, blockedIcon)
	}

	finishedIcon := renderStatusIcon(model.RunFinished, "⠋")
	if !strings.Contains(finishedIcon, "✓") {
		t.Fatalf("expected a check mark for finished, got %q", finishedIcon)
	}
	if statusColorHex(model.RunFinished) != theme.Blue || !strings.Contains(finishedIcon, "126;156;216") {
		t.Fatalf("expected finished status to use Kanagawa blue %s, got %q", theme.Blue, finishedIcon)
	}

	failedIcon := renderStatusIcon(model.RunFailed, "⠋")
	if !strings.Contains(failedIcon, "✗") {
		t.Fatalf("expected a cross for failed, got %q", failedIcon)
	}
	if statusColorHex(model.RunFailed) != theme.Red || failedIcon != defaultStyles().statusStyle(model.RunFailed).Render("✗") {
		t.Fatalf("expected failed status to use Kanagawa red %s with readable contrast, got %q", theme.Red, failedIcon)
	}

	workingIcon := renderStatusIcon(model.RunWorking, "⠙")
	if !strings.Contains(workingIcon, "⠙") {
		t.Fatalf("expected braille spinner frame for working, got %q", workingIcon)
	}

	queuedBadge := renderRunStatusBadge(model.Run{Status: model.RunQueued, Priority: model.PriorityCritical}, "⠋", defaultStyles())
	if !strings.Contains(queuedBadge, "◷") || !strings.Contains(queuedBadge, "P0") {
		t.Fatalf("expected queued badge with amber clock and P0, got %q", queuedBadge)
	}

	m, _, _, _ := newTestHarnessModel(t)
	row := m.renderIssueRow(m.issues[0], 70, false, false)
	if !strings.Contains(row, "#42") || !strings.Contains(row, "Implement TUI dashboard") {
		t.Fatalf("expected issue id and title in row, got %q", row)
	}
	if strings.Contains(row, "1. #42") || strings.Contains(row, "1) #42") {
		t.Fatalf("issue rows must not be numbered, got %q", row)
	}
}

func TestLiveSubscriptionUpdatesAgentStatus(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	ch := make(chan ipc.Event, 2)
	_, _ = m.Update(subConnectedMsg{ch: ch, cancel: func() {}})

	updated := model.Run{
		ID:           "run-1",
		Project:      "alpha",
		Source:       "github",
		IssueID:      "42",
		Harness:      "claude",
		Model:        "opus",
		AssignedHost: "local",
		Status:       model.RunBlocked,
		StatusMsg:    "Approve plan?",
	}
	_, _ = m.Update(subEventMsg{ev: ipc.Event{Type: "run.updated", Run: &updated}})

	runs := m.visibleRuns()
	if len(runs) == 0 || runs[0].Status != model.RunBlocked || runs[0].StatusMsg != "Approve plan?" {
		t.Fatalf("expected live run update applied, got %+v", runs)
	}
}

func TestCancelAndCleanupShortcut(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabAgents
	selectAgentByID(t, m, "run-1")

	cmd := sendKey(m, "x")
	pumpCmd(m, cmd)
	if len(daemon.closedCalls()) != 1 || daemon.closedCalls()[0].id != "run-1" {
		t.Fatalf("expected CloseRun for active run-1, got %+v", daemon.closedCalls())
	}

	for _, r := range m.visibleRuns() {
		if r.ID == "run-1" {
			t.Fatalf("expected a run the user closed to leave the live Agents list")
		}
	}
	m.runs[1].Status = model.RunFinished
	m.runs[1].WorktreePath = "/tmp/wt-2"
	m.selectMainTab(tabHistory)
	selectAgentByID(t, m, "run-2")
	cmd = sendKey(m, "x")
	pumpCmd(m, cmd)
	if len(daemon.closedCalls()) != 2 || daemon.closedCalls()[1].id != "run-2" {
		t.Fatalf("expected CloseRun for finished run-2 with a kept worktree, got %+v", daemon.closedCalls())
	}

	m.runs[1].WorktreePath = ""
	sendKey(m, "x")
	if len(daemon.closedCalls()) != 2 || !m.toastErr || !strings.Contains(m.toastText, "no worktree left") {
		t.Fatalf("expected no CloseRun once worktree is gone, got %+v toast=%q", daemon.closedCalls(), m.toastText)
	}
}

func TestResumeAndProxyShortcuts(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)

	m.runs = []model.Run{
		{
			ID:           "run-interrupted",
			Project:      "alpha",
			Source:       "github",
			IssueID:      "55",
			Harness:      "claude",
			Model:        "opus",
			AssignedHost: "mac-studio",
			RexHost:      "mac-studio",
			RexBlockID:   "blk-99",
			WorktreePath: "/tmp/wt-55",
			Status:       model.RunFailed,
			StatusMsg:    "interrupted by rex restart",
		},
		{
			ID:           "run-no-wt",
			Project:      "alpha",
			Source:       "github",
			IssueID:      "56",
			Harness:      "claude",
			AssignedHost: "local",
			Status:       model.RunFailed,
			StatusMsg:    "failed before worktree",
		},
	}
	m.activePane = paneMain
	m.mainTab = tabHistory
	m.agentCursor = 0

	proxyCmd := sendKey(m, "p")
	pumpCmd(m, proxyCmd)
	if m.toastErr || !strings.Contains(m.toastText, "Proxied run run-interrupted") {
		t.Fatalf("expected proxy success toast, got err=%v text=%q", m.toastErr, m.toastText)
	}
	if calls := daemon.actions().forwards; len(calls) != 1 || calls[0].ID != "run-interrupted" {
		t.Fatalf("expected p to ask the daemon for a forward, got %+v", calls)
	}

	resumeCmd := sendKey(m, "u")
	pumpCmd(m, resumeCmd)
	if len(daemon.resumedIDs) != 1 || daemon.resumedIDs[0] != "run-interrupted" {
		t.Fatalf("expected ResumeRun called for run-interrupted, got %v", daemon.resumedIDs)
	}
	if m.toastErr || !strings.Contains(m.toastText, "Resumed run run-interrupted") {
		t.Fatalf("expected resume toast, got err=%v text=%q", m.toastErr, m.toastText)
	}

	selectAgentByID(t, m, "run-no-wt")
	sendKey(m, "u")
	if len(daemon.resumedIDs) != 1 {
		t.Fatalf("expected ResumeRun NOT called when run has no preserved worktree, got %v", daemon.resumedIDs)
	}
	if !m.toastErr || !strings.Contains(m.toastText, "no preserved worktree") {
		t.Fatalf("expected no preserved worktree error toast, got err=%v text=%q", m.toastErr, m.toastText)
	}
}
