package tui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/hosts"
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
		SubagentsNote:  req.SubagentsNote,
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

func viewText(m *Model) string {
	return xansi.Strip(m.View().Content)
}

func bgSequence(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("48;2;%d;%d;%dm", r>>8, g>>8, b>>8)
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

func TestKeyboardNavigationAndTabs(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)

	if m.activePane != paneProjects {
		t.Fatalf("expected initial paneProjects, got %v", m.activePane)
	}
	if m.mainTabIdx != 0 {
		t.Fatalf("expected initial mainTabIdx 0 (Agents), got %d", m.mainTabIdx)
	}

	for _, key := range []string{"l", "right", "tab", "shift+tab", "e", "q"} {
		sendKey(m, key)
		if m.activePane != paneProjects || m.mainTabIdx != 0 {
			t.Fatalf("expected %s to do nothing in the Projects sidebar, got pane=%v tab=%d", key, m.activePane, m.mainTabIdx)
		}
	}
	if strings.Contains(viewRaw(m), m.styles.tabActive.Render(m.agentsTabLabel())) {
		t.Fatalf("expected no workspace tab selected while the sidebar is focused")
	}
	pumpCmd(m, sendKey(m, "enter"))
	if m.activePane != paneMain {
		t.Fatalf("expected Enter on a project to drill into its workspace, got %v", m.activePane)
	}
	if !strings.Contains(viewRaw(m), m.styles.tabActive.Render(m.agentsTabLabel())) {
		t.Fatalf("expected the Agents tab selected once inside the workspace")
	}
	for _, key := range []string{"h", "left", "tab"} {
		sendKey(m, key)
		if m.activePane != paneMain {
			t.Fatalf("expected %s not to leave the workspace, got %v", key, m.activePane)
		}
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
	if m.mainTabIdx != 1 {
		t.Fatalf("expected Issues tab (1) after e from Agents, got %d", m.mainTabIdx)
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
	if m.mainTabIdx != 0 {
		t.Fatalf("expected e from Issues to wrap to Agents (0), got %d", m.mainTabIdx)
	}
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatalf("e should not quit")
		}
	}

	cmd = sendKey(m, "q")
	if m.quitting {
		t.Fatalf("lowercase q must NOT quit TUI")
	}
	if m.mainTabIdx != 1 {
		t.Fatalf("expected Issues tab (1) after q, got %d", m.mainTabIdx)
	}
	pumpCmd(m, cmd)
	if len(m.issues) != 3 {
		t.Fatalf("expected 3 issues loaded after switching back to Issues, got %d", len(m.issues))
	}

	sendKey(m, "q")
	if m.mainTabIdx != 0 {
		t.Fatalf("expected Agents tab (0) after q from Issues, got %d", m.mainTabIdx)
	}

	sendKey(m, "f")
	if m.filterAgentsByProject {
		t.Fatalf("expected filterAgentsByProject false after f")
	}
	if len(m.visibleRuns()) != 3 {
		t.Fatalf("expected all 3 runs visible when filter off, got %d", len(m.visibleRuns()))
	}
	if !strings.Contains(viewRaw(m), "· all projects") {
		t.Fatalf("expected the header to say when agents from all projects are shown")
	}
	enterCmd := sendKey(m, "enter")
	pumpCmd(m, enterCmd)
	if len(daemon.focusedIDs) != 1 || daemon.focusedIDs[0] != "run-1" {
		t.Fatalf("expected FocusRun called for run-1, got %v", daemon.focusedIDs)
	}

	quitCmd := sendKey(m, "Q")
	if !m.quitting {
		t.Fatalf("uppercase Q should set quitting")
	}
	if quitCmd == nil {
		t.Fatalf("uppercase Q should return tea.Quit")
	}
	if _, ok := quitCmd().(tea.QuitMsg); !ok {
		t.Fatalf("expected tea.QuitMsg from uppercase Q")
	}
}

func TestMouseClickFocusTabAndWheel(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	lay := m.computeLayout()

	if len(lay.tabs) != 2 {
		t.Fatalf("expected exactly 2 workspace tabs (Agents, Issues), got %d", len(lay.tabs))
	}
	githubTab := lay.tabs[1]
	_, ghCmd := m.Update(tea.MouseClickMsg{
		X:      githubTab.startX + 1,
		Y:      lay.mainTabY,
		Button: tea.MouseLeft,
	})
	pumpCmd(m, ghCmd)
	if m.activePane != paneMain {
		t.Fatalf("expected clicking GitHub tab to focus paneMain, got %v", m.activePane)
	}
	if m.mainTabIdx != 1 {
		t.Fatalf("expected clicking GitHub tab to switch mainTabIdx to 1, got %d", m.mainTabIdx)
	}

	m.activePane = paneProjects
	_, _ = m.Update(tea.MouseClickMsg{
		X:      lay.mainX + 3,
		Y:      lay.issuesListStartY + 1,
		Button: tea.MouseLeft,
	})
	if m.activePane != paneMain {
		t.Fatalf("expected left-click inside right pane to focus paneMain, got %v", m.activePane)
	}
	if m.issueCursor != 1 {
		t.Fatalf("expected issueCursor 1 from clicking second row, got %d", m.issueCursor)
	}
	if m.issueDetail != nil {
		t.Fatalf("first click focusing pane should not open issue detail modal yet")
	}

	_, _ = m.Update(tea.MouseClickMsg{
		X:      lay.mainX + 3,
		Y:      lay.issuesListStartY + 1,
		Button: tea.MouseLeft,
	})
	if m.issueDetail == nil {
		t.Fatalf("clicking already-selected issue row should trigger Enter and open expanded issueDetailView")
	}
	sendKey(m, "esc")
	if m.issueDetail != nil {
		t.Fatalf("esc should close issueDetailView")
	}

	agentsTab := lay.tabs[0]
	_, _ = m.Update(tea.MouseClickMsg{
		X:      agentsTab.startX + 1,
		Y:      lay.mainTabY,
		Button: tea.MouseLeft,
	})
	if m.mainTabIdx != 0 {
		t.Fatalf("expected clicking Agents tab to switch mainTabIdx to 0, got %d", m.mainTabIdx)
	}

	_, _ = m.Update(tea.MouseWheelMsg{
		X:      lay.mainX + 2,
		Y:      lay.agentsListStartY,
		Button: tea.MouseWheelDown,
	})
	if m.agentCursor != 1 {
		t.Fatalf("expected wheel down over agents workspace to move agentCursor to 1, got %d", m.agentCursor)
	}
	_, _ = m.Update(tea.MouseWheelMsg{
		X:      lay.mainX + 2,
		Y:      lay.agentsListStartY,
		Button: tea.MouseWheelUp,
	})
	if m.agentCursor != 0 {
		t.Fatalf("expected wheel up over agents workspace to move agentCursor to 0, got %d", m.agentCursor)
	}
}

func TestDispatchWizardDesignNativePlan(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTabIdx = 1
	m.issueCursor = 0

	sendKey(m, "d")
	if m.wizard == nil {
		t.Fatalf("expected wizard open on d")
	}

	sendKey(m, "1")
	if m.wizard.currentStep() != stepDesignHook {
		t.Fatalf("expected stepDesignHook for design task, got %v", m.wizard.currentStep())
	}
	sendKey(m, "2")
	if m.wizard.currentStep() != stepHarness {
		t.Fatalf("expected stepHarness, got %v", m.wizard.currentStep())
	}
	sendKey(m, "1")
	if m.wizard.currentStep() != stepModel {
		t.Fatalf("expected stepModel, got %v", m.wizard.currentStep())
	}
	sendKey(m, "1")
	if m.wizard.currentStep() != stepEffort {
		t.Fatalf("expected stepEffort, got %v", m.wizard.currentStep())
	}
	sendKey(m, "3")
	if m.wizard.currentStep() != stepSubagents {
		t.Fatalf("expected stepSubagents, got %v", m.wizard.currentStep())
	}
	sendKey(m, "1")
	if m.wizard.currentStep() != stepTargetHost {
		t.Fatalf("expected 0 sub-agents to advance straight to stepTargetHost, got %v", m.wizard.currentStep())
	}
	sendKey(m, "1")
	if m.wizard.currentStep() != stepPriority {
		t.Fatalf("expected stepPriority, got %v", m.wizard.currentStep())
	}
	finalCmd := sendKey(m, "2")
	if m.wizard != nil {
		t.Fatalf("expected wizard closed after priority step on design task (delivery skipped)")
	}
	pumpCmd(m, finalCmd)

	if len(daemon.startedReqs) != 1 {
		t.Fatalf("expected 1 StartRun call, got %d", len(daemon.startedReqs))
	}
	got := daemon.startedReqs[0]
	if got.Project != "alpha" || got.Source != "github" || got.IssueID != "42" {
		t.Fatalf("unexpected issue identity: %+v", got)
	}
	if got.Task != model.TaskDesign {
		t.Fatalf("expected TaskDesign, got %q", got.Task)
	}
	if got.DesignHook != "native-plan" {
		t.Fatalf("expected design hook native-plan, got %q", got.DesignHook)
	}
	if got.Harness != "claude" || got.Model != "" || got.Effort != "high" {
		t.Fatalf("unexpected harness/model/effort: %+v", got)
	}
	if strings.Contains(m.toastCLI, "--model") {
		t.Fatalf("expected default model to omit --model from CLI, got %q", m.toastCLI)
	}
	if got.Subagents != model.SubagentsNone || got.SubagentsNote != "" {
		t.Fatalf("unexpected subagents: %+v", got)
	}
	if got.TargetHost != "auto" || got.Priority != model.PriorityHigh {
		t.Fatalf("unexpected host/priority: %+v", got)
	}
	if got.DeliveryMethod != "" {
		t.Fatalf("expected empty delivery method for design task, got %q", got.DeliveryMethod)
	}
}

func TestDispatchWizardImplementAdversarial(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTabIdx = 1
	m.issueCursor = 1

	sendKey(m, "d")
	sendKey(m, "2")
	if m.wizard.currentStep() != stepHarness {
		t.Fatalf("expected implement task to skip design hook and go to stepHarness, got %v", m.wizard.currentStep())
	}
	discCmd := sendKey(m, "3")
	pumpCmd(m, discCmd)
	sendKey(m, "2")
	if !m.wizard.editingCustomModel {
		t.Fatalf("expected option 2 (Custom model...) to open inline custom model input")
	}
	for _, ch := range "gpt-5.4" {
		sendKey(m, string(ch))
	}
	sendKey(m, "enter")
	sendKey(m, "4")
	sendKey(m, "2")
	if !m.wizard.editingSubagentNote {
		t.Fatalf("expected selecting 2-5 sub-agents to open inline note input")
	}
	sendKey(m, "enter")
	if m.wizard.currentStep() != stepTargetHost {
		t.Fatalf("expected enter on inline subagent note to advance to stepTargetHost, got %v", m.wizard.currentStep())
	}
	sendKey(m, "2")
	sendKey(m, "1")
	if m.wizard.currentStep() != stepDelivery {
		t.Fatalf("expected stepDelivery for implement task, got %v", m.wizard.currentStep())
	}
	finalCmd := sendKey(m, "1")
	if m.wizard != nil {
		t.Fatalf("expected wizard closed after delivery step")
	}
	pumpCmd(m, finalCmd)

	if len(daemon.startedReqs) != 1 {
		t.Fatalf("expected 1 StartRun call, got %d", len(daemon.startedReqs))
	}
	got := daemon.startedReqs[0]
	if got.IssueID != "43" || got.Task != model.TaskImplement {
		t.Fatalf("unexpected task/issue: %+v", got)
	}
	if got.DesignHook != "" {
		t.Fatalf("expected empty design hook for implement task, got %q", got.DesignHook)
	}
	if got.Harness != "codex" || got.Model != "gpt-5.4" || got.Effort != "xhigh" {
		t.Fatalf("unexpected harness/model/effort: %+v", got)
	}
	if got.Subagents != model.SubagentsSmall {
		t.Fatalf("expected subagents 2-5, got %q", got.Subagents)
	}
	if got.TargetHost != "local" || got.Priority != model.PriorityCritical {
		t.Fatalf("unexpected host/priority: %+v", got)
	}
	if got.DeliveryMethod != "adversarial" {
		t.Fatalf("expected adversarial delivery, got %q", got.DeliveryMethod)
	}
}

func TestDispatchWizardDesignImplementLavishHumanReviewAndNote(t *testing.T) {
	m, daemon, runner, _ := newTestHarnessModel(t)
	runner.runFn = func(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
		if name == "agy" && len(args) == 1 && args[0] == "models" {
			return []byte("gemini-3-pro\ngemini-3-flash\n"), nil, nil
		}
		return nil, nil, nil
	}
	m.activePane = paneMain
	m.mainTabIdx = 1
	m.issueCursor = 2

	sendKey(m, "d")
	sendKey(m, "3")
	if m.wizard.currentStep() != stepDesignHook {
		t.Fatalf("expected stepDesignHook for design+implement, got %v", m.wizard.currentStep())
	}
	sendKey(m, "1")
	discCmd := sendKey(m, "2")
	pumpCmd(m, discCmd)
	sendKey(m, "2")
	sendKey(m, "5")
	sendKey(m, "3")
	if !m.wizard.editingSubagentNote {
		t.Fatalf("expected inline sub-agent note input open for 5-10 tier")
	}
	for _, ch := range "Split backend and UI" {
		sendKey(m, string(ch))
	}
	sendKey(m, "enter")
	if m.wizard.currentStep() != stepTargetHost {
		t.Fatalf("expected stepTargetHost after note, got %v", m.wizard.currentStep())
	}
	sendKey(m, "3")
	sendKey(m, "3")
	if m.wizard.currentStep() != stepDelivery {
		t.Fatalf("expected stepDelivery, got %v", m.wizard.currentStep())
	}
	finalCmd := sendKey(m, "2")
	if m.wizard != nil {
		t.Fatalf("expected wizard closed")
	}
	pumpCmd(m, finalCmd)

	if len(daemon.startedReqs) != 1 {
		t.Fatalf("expected 1 StartRun call, got %d", len(daemon.startedReqs))
	}
	got := daemon.startedReqs[0]
	if got.IssueID != "44" || got.Task != model.TaskDesignImplement {
		t.Fatalf("unexpected task/issue: %+v", got)
	}
	if got.DesignHook != "lavish-axi" {
		t.Fatalf("expected lavish-axi design hook, got %q", got.DesignHook)
	}
	if got.Harness != "agy" || got.Model != "gemini-3-pro" || got.Effort != "xhigh" {
		t.Fatalf("unexpected harness/model/effort: %+v", got)
	}
	if got.Subagents != model.SubagentsMedium {
		t.Fatalf("expected subagents 5-10, got %q", got.Subagents)
	}
	if got.SubagentsNote != "Split backend and UI" {
		t.Fatalf("expected custom subagents note, got %q", got.SubagentsNote)
	}
	if got.TargetHost != "mac-studio" || got.Priority != model.PriorityNormal {
		t.Fatalf("unexpected host/priority: %+v", got)
	}
	if got.DeliveryMethod != "human-review" {
		t.Fatalf("expected human-review delivery, got %q", got.DeliveryMethod)
	}
	if !strings.Contains(m.toastCLI, "dispatch run start") || !strings.Contains(m.toastCLI, "--delivery human-review") {
		t.Fatalf("expected equivalent CLI command in toastCLI, got %q", m.toastCLI)
	}
}

func TestStatusRenderingColorsAndUnnumberedIssues(t *testing.T) {

	blockedIcon := renderStatusIcon(model.RunBlocked, "⠋")
	if !strings.Contains(blockedIcon, "●") {
		t.Fatalf("expected solid dot for blocked, got %q", blockedIcon)
	}
	if statusColorHex(model.RunBlocked) != "#eab308" || !strings.Contains(blockedIcon, "234;179;8") {
		t.Fatalf("expected blocked status to use yellow #eab308, got %q", blockedIcon)
	}

	finishedIcon := renderStatusIcon(model.RunFinished, "⠋")
	if !strings.Contains(finishedIcon, "●") {
		t.Fatalf("expected solid dot for finished, got %q", finishedIcon)
	}
	if statusColorHex(model.RunFinished) != "#3b82f6" || !strings.Contains(finishedIcon, "59;130;246") {
		t.Fatalf("expected finished status to use blue #3b82f6, got %q", finishedIcon)
	}

	failedIcon := renderStatusIcon(model.RunFailed, "⠋")
	if !strings.Contains(failedIcon, "●") {
		t.Fatalf("expected solid dot for failed, got %q", failedIcon)
	}
	if statusColorHex(model.RunFailed) != "#ef4444" || !strings.Contains(failedIcon, "239;68;68") {
		t.Fatalf("expected failed status to use red #ef4444, got %q", failedIcon)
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

func TestAddProjectAndRegisterHostModals(t *testing.T) {
	m, _, runner, st := newTestHarnessModel(t)
	repoDir := filepath.Join(t.TempDir(), "gamma")
	runner.runFn = func(_ context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case name == "git" && joined == "rev-parse --show-toplevel":
			return []byte(repoDir + "\n"), nil, nil
		case name == "git" && joined == "remote get-url origin":
			return []byte("git@github.com:acme/gamma.git\n"), nil, nil
		default:
			return []byte("ok\n"), nil, nil
		}
	}

	sendKey(m, "a")
	if m.addProjModal != nil {
		t.Fatalf("expected a to no longer open Add Project; projects are added from the sidebar")
	}
	m.activePane = paneProjects
	sendKey(m, "g")
	sendKey(m, "enter")
	if m.addProjModal == nil {
		t.Fatalf("expected Enter on the sidebar's [+ Add Project] to open the Directory Explorer")
	}
	if m.addProjModal.manualMode {
		t.Fatalf("expected addProjectModal to open in Directory Explorer mode by default")
	}
	sendKey(m, "t")
	if !m.addProjModal.manualMode {
		t.Fatalf("expected t to toggle manual path input mode")
	}
	for _, ch := range repoDir {
		sendKey(m, string(ch))
	}
	addCmd := sendKey(m, "enter")
	pumpCmd(m, addCmd)
	if m.addProjModal != nil {
		t.Fatalf("expected addProjectModal closed after successful add")
	}
	saved, err := st.GetProject("gamma")
	if err != nil {
		t.Fatalf("expected project gamma persisted in store: %v", err)
	}
	if saved.Owner != "acme" || saved.Repo != "gamma" {
		t.Fatalf("unexpected project metadata: %+v", saved)
	}

	pumpCmd(m, sendKey(m, "H"))
	if m.addHostModal == nil {
		t.Fatalf("expected Add Host open after H")
	}
	if m.addHostModal.step != hostStepPick || m.addHostModal.discovering {
		t.Fatalf("expected Add Host to start on the finished machine picker, got step=%v discovering=%v", m.addHostModal.step, m.addHostModal.discovering)
	}
	sendKey(m, "enter")
	if m.addHostModal.step != hostStepAlias {
		t.Fatalf("expected Enter on 'Enter an address manually' to ask for a name, got %v", m.addHostModal.step)
	}
	for _, ch := range "mini" {
		sendKey(m, string(ch))
	}
	sendKey(m, "enter")
	if m.addHostModal.step != hostStepEndpoint {
		t.Fatalf("expected hostStepEndpoint after alias, got %v", m.addHostModal.step)
	}
	for _, ch := range "ssh://dev@mini.tailnet.ts.net" {
		sendKey(m, string(ch))
	}
	sendKey(m, "enter")
	if m.addHostModal.step != hostStepProjectsRoot {
		t.Fatalf("expected hostStepProjectsRoot after endpoint, got %v", m.addHostModal.step)
	}
	regCmd := sendKey(m, "enter")
	pumpCmd(m, regCmd)
	if m.addHostModal != nil {
		t.Fatalf("expected registerHostModal closed after registration")
	}
	foundHost := false
	for _, h := range m.hosts {
		if h.Alias == "mini" {
			foundHost = true
			break
		}
	}
	if !foundHost {
		t.Fatalf("expected host mini added to model hosts, got %+v", m.hosts)
	}
	foundRexInstall := false
	foundRexAdd := false
	runner.mu.Lock()
	for _, cmdStr := range runner.commands {
		if strings.Contains(cmdStr, "rex server install ssh://dev@mini.tailnet.ts.net") {
			foundRexInstall = true
		}
		if strings.Contains(cmdStr, "rex hosts add mini ssh://dev@mini.tailnet.ts.net") {
			foundRexAdd = true
		}
	}
	runner.mu.Unlock()
	if !foundRexInstall || !foundRexAdd {
		t.Fatalf("expected rex server install and rex hosts add commands, got %v", runner.commands)
	}
}

func TestCancelAndCleanupShortcut(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTabIdx = 0
	m.agentCursor = 0

	cmd := sendKey(m, "x")
	pumpCmd(m, cmd)
	if len(daemon.cancelledIDs) != 1 || daemon.cancelledIDs[0] != "run-1" {
		t.Fatalf("expected CancelRun for active run-1, got %v", daemon.cancelledIDs)
	}

	for _, r := range m.visibleRuns() {
		if r.ID == "run-1" {
			t.Fatalf("expected a run the user cancelled to leave the live Agents list")
		}
	}

	m.agentCursor = 0
	m.runs[1].Status = model.RunFinished
	cmd = sendKey(m, "x")
	pumpCmd(m, cmd)
	if len(daemon.cleanedIDs) != 1 || daemon.cleanedIDs[0] != "run-2" {
		t.Fatalf("expected CleanupRun for unseen terminal run-2, got %v", daemon.cleanedIDs)
	}
}

func TestWizardBackNavigationAndDynamicModels(t *testing.T) {
	m, _, runner, _ := newTestHarnessModel(t)
	runner.runFn = func(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
		if name == "agy" && len(args) == 1 && args[0] == "models" {
			return []byte("gemini-3-pro\ngemini-3-ultra-preview\n"), nil, nil
		}
		return nil, nil, nil
	}

	m.activePane = paneMain
	m.mainTabIdx = 1
	sendKey(m, "d")
	sendKey(m, "2")
	if m.wizard.currentStep() != stepHarness {
		t.Fatalf("expected stepHarness, got %v", m.wizard.currentStep())
	}
	sendKey(m, "backspace")
	if m.wizard.currentStep() != stepTask {
		t.Fatalf("expected backspace to go back to stepTask, got %v", m.wizard.currentStep())
	}
	sendKey(m, "2")
	discCmd := sendKey(m, "2")
	pumpCmd(m, discCmd)

	foundDiscovered := false
	for _, opt := range m.wizard.optionsForStep(stepModel) {
		if opt.Value == "gemini-3-ultra-preview" {
			foundDiscovered = true
			break
		}
	}
	if !foundDiscovered {
		t.Fatalf("expected dynamically discovered agy model in wizard options, got %+v", m.wizard.optionsForStep(stepModel))
	}
}

func TestTopLeftAddProjectAndDirectoryExplorer(t *testing.T) {
	emptyTmp := t.TempDir()
	emptyCfg := config.DefaultConfig(emptyTmp)
	emptyStore, err := store.Open(emptyCfg.DBPath(), emptyCfg.RunsDir())
	if err != nil {
		t.Fatalf("open empty store: %v", err)
	}
	t.Cleanup(func() { _ = emptyStore.Close() })
	emptyModel := newModelWithDeps(emptyCfg, emptyStore, &fakeRunner{}, &fakeDaemon{}, nil)
	if emptyModel.projectCursor != 0 {
		t.Fatalf("expected projectCursor 0 when 0 projects exist, got %d", emptyModel.projectCursor)
	}

	fakeHome := t.TempDir()
	projectsDir := filepath.Join(fakeHome, "projects")
	notesDir := filepath.Join(projectsDir, "notes")
	repo1Dir := filepath.Join(projectsDir, "my-app")
	repo2Dir := filepath.Join(projectsDir, "quick-repo")
	for _, d := range []string{notesDir, repo1Dir, repo2Dir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	for _, repoDir := range []string{repo1Dir, repo2Dir} {
		cmd := exec.Command("git", "init", repoDir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init %s: %v (%s)", repoDir, err, string(out))
		}
	}
	t.Setenv("HOME", fakeHome)

	m, _, _, st := newTestHarnessModel(t)
	m.runner = execx.NewOSRunner()

	if m.projectCursor != 1 {
		t.Fatalf("expected initial projectCursor 1 when projects exist, got %d", m.projectCursor)
	}
	projPaneView := m.renderProjectsPane(m.computeLayout())
	addIdx := strings.Index(projPaneView, "[+ Add Project]")
	alphaIdx := strings.Index(projPaneView, "alpha")
	if addIdx < 0 || alphaIdx < 0 || addIdx > alphaIdx {
		t.Fatalf("expected [+ Add Project] rendered at index 0 above alpha; addIdx=%d alphaIdx=%d\n%s", addIdx, alphaIdx, projPaneView)
	}

	sendKey(m, "k")
	if m.projectCursor != 0 {
		t.Fatalf("expected projectCursor 0 after k, got %d", m.projectCursor)
	}
	sendKey(m, "enter")
	if m.addProjModal == nil {
		t.Fatalf("expected Directory Explorer modal open after Enter on index 0")
	}
	if m.addProjModal.currentDir != projectsDir {
		t.Fatalf("expected explorer to default to %s, got %s", projectsDir, m.addProjModal.currentDir)
	}

	explorerView := viewText(m)
	if !strings.Contains(explorerView, "[git]") || !strings.Contains(explorerView, "my-app/") || !strings.Contains(explorerView, "notes/") {
		t.Fatalf("expected explorer view to show my-app/ with [git] badge and notes/, got:\n%s", explorerView)
	}

	foundMyApp := false
	for i, e := range m.addProjModal.entries {
		if e.name == "my-app" {
			if !e.isGit {
				t.Fatalf("expected my-app marked as git repo")
			}
			m.addProjModal.cursor = i
			foundMyApp = true
		}
		if e.name == "notes" && e.isGit {
			t.Fatalf("expected notes NOT marked as git repo")
		}
	}
	if !foundMyApp {
		t.Fatalf("expected my-app in explorer entries, got %+v", m.addProjModal.entries)
	}

	sendKey(m, "enter")
	if m.addProjModal.currentDir != repo1Dir {
		t.Fatalf("expected Enter to enter %s, got %s", repo1Dir, m.addProjModal.currentDir)
	}
	if len(m.addProjModal.entries) == 0 || m.addProjModal.entries[0].kind != entryAddCurrent {
		t.Fatalf("expected [+ Add current directory] at top inside git repo, got %+v", m.addProjModal.entries)
	}
	addCmd := sendKey(m, "enter")
	pumpCmd(m, addCmd)
	if m.addProjModal != nil {
		t.Fatalf("expected explorer closed after adding current directory")
	}
	saved1, err := st.GetProject("my-app")
	if err != nil {
		t.Fatalf("expected my-app saved in store: %v", err)
	}
	if saved1.Name != "my-app" {
		t.Fatalf("unexpected saved project: %+v", saved1)
	}

	lay := m.computeLayout()
	_, _ = m.Update(tea.MouseClickMsg{
		X:      lay.leftX + 3,
		Y:      lay.projectsListStartY,
		Button: tea.MouseLeft,
	})
	if m.addProjModal == nil {
		t.Fatalf("expected direct mouse click on top-left index 0 to open Directory Explorer")
	}
	for i, e := range m.addProjModal.entries {
		if e.name == "quick-repo" {
			m.addProjModal.cursor = i
			break
		}
	}
	quickCmd := sendKey(m, " ")
	pumpCmd(m, quickCmd)
	if m.addProjModal != nil {
		t.Fatalf("expected Space quick-add on [git] directory to add and close modal")
	}
	if _, err := st.GetProject("quick-repo"); err != nil {
		t.Fatalf("expected quick-repo persisted via Space quick-add: %v", err)
	}
}

func TestHarnessSettingsModalToggleAndPersist(t *testing.T) {

	m, _, _, _ := newTestHarnessModel(t)
	homeDir := t.TempDir()
	secondaryDir := filepath.Join(homeDir, ".claude-alt")
	if err := os.MkdirAll(secondaryDir, 0o755); err != nil {
		t.Fatalf("mkdir .claude-alt: %v", err)
	}
	m.harnessReg.SetHomeDir(homeDir)
	m.harnesses = m.harnessReg.DetectLocal(context.Background())

	sendKey(m, "s")
	if m.settingsModal == nil {
		t.Fatalf("expected harness settings modal open after s")
	}

	settingsView := viewRaw(m)
	if !strings.Contains(settingsView, "✓") || !strings.Contains(settingsView, "34;197;94") {
		t.Fatalf("expected green checkmark ✓ (#22c55e) in settings view")
	}
	if !strings.Contains(settingsView, "claude-alt") || !strings.Contains(settingsView, "(auto)") || !strings.Contains(settingsView, "CLAUDE_CONFIG_DIR") {
		t.Fatalf("expected auto-detected claude-alt with (auto) and CLAUDE_CONFIG_DIR in view:\n%s", settingsView)
	}

	secIdx := -1
	for i, item := range m.settingsModal.items {
		if item.Name == "claude-alt" {
			secIdx = i
			break
		}
	}
	if secIdx < 0 {
		t.Fatalf("expected claude-alt in settings items, got %+v", m.settingsModal.items)
	}
	m.settingsModal.cursor = secIdx
	sendKey(m, " ")

	reloadedCfg, err := config.Load(m.cfg.BaseDir)
	if err != nil {
		t.Fatalf("reload config after toggle: %v", err)
	}
	if hc, ok := reloadedCfg.Harnesses["claude-alt"]; !ok || !hc.Disabled {
		t.Fatalf("expected claude-alt persisted as disabled in config.yaml, got ok=%v hc=%+v", ok, hc)
	}

	sendKey(m, "esc")
	if m.settingsModal != nil {
		t.Fatalf("expected esc to close settings modal")
	}

	m.activePane = paneMain
	m.mainTabIdx = 1
	sendKey(m, "d")
	sendKey(m, "2")
	for _, opt := range m.wizard.optionsForStep(stepHarness) {
		if opt.Value == "claude-alt" {
			t.Fatalf("expected disabled claude-alt hidden from Dispatch Wizard")
		}
	}
	sendKey(m, "esc")
	sendKey(m, "esc")

	sendKey(m, "s")
	for i, item := range m.settingsModal.items {
		if item.Name == "claude-alt" {
			m.settingsModal.cursor = i
			break
		}
	}
	sendKey(m, "enter")
	reloadedCfg2, err := config.Load(m.cfg.BaseDir)
	if err != nil {
		t.Fatalf("reload config after re-enable: %v", err)
	}
	if hc, ok := reloadedCfg2.Harnesses["claude-alt"]; !ok || hc.Disabled {
		t.Fatalf("expected claude-alt persisted as enabled in config.yaml, got ok=%v hc=%+v", ok, hc)
	}

	sendKey(m, "n")
	if !m.settingsModal.adding {
		t.Fatalf("expected n to open inline Add Harness Profile form")
	}
	for _, ch := range "claude-work" {
		sendKey(m, string(ch))
	}
	sendKey(m, "enter")
	sendKey(m, "enter")
	for _, ch := range "CLAUDE_CONFIG_DIR=~/.claude-work" {
		sendKey(m, string(ch))
	}
	sendKey(m, "enter")
	if m.settingsModal.adding {
		t.Fatalf("expected Add Harness Profile form to close after submit, err=%q", m.settingsModal.errText)
	}
	reloadedCfg3, err := config.Load(m.cfg.BaseDir)
	if err != nil {
		t.Fatalf("reload config after upsert profile: %v", err)
	}
	workHC, ok := reloadedCfg3.Harnesses["claude-work"]
	if !ok || workHC.Adapter != "claude" || workHC.Env["CLAUDE_CONFIG_DIR"] != "~/.claude-work" {
		t.Fatalf("expected claude-work persisted in config.yaml, got ok=%v hc=%+v", ok, workHC)
	}

	sendKey(m, "esc")
	m.activePane = paneMain
	m.mainTabIdx = 1
	sendKey(m, "d")
	sendKey(m, "2")
	foundSec := false
	foundWork := false
	for _, opt := range m.wizard.optionsForStep(stepHarness) {
		if opt.Value == "claude-alt" {
			foundSec = true
		}
		if opt.Value == "claude-work" {
			foundWork = true
		}
	}
	if !foundSec || !foundWork {
		t.Fatalf("expected both claude-alt and claude-work in Dispatch Wizard options, got %+v", m.wizard.optionsForStep(stepHarness))
	}
}

func TestResumeAndProxyShortcuts(t *testing.T) {
	m, daemon, runner, _ := newTestHarnessModel(t)
	runner.runFn = func(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
		if name == "rex" && strings.Contains(strings.Join(args, " "), "forward open") {
			return []byte("http://127.0.0.1:41234\n"), nil, nil
		}
		return nil, nil, nil
	}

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
	m.mainTabIdx = 0
	m.agentCursor = 0

	proxyCmd := sendKey(m, "p")
	pumpCmd(m, proxyCmd)
	if m.toastErr || !strings.Contains(m.toastText, "Proxied remote run run-interrupted") {
		t.Fatalf("expected proxy success toast, got err=%v text=%q", m.toastErr, m.toastText)
	}
	foundForward := false
	runner.mu.Lock()
	for _, cmdStr := range runner.commands {
		if cmdStr == "rex -S mac-studio forward open blk-99" {
			foundForward = true
			break
		}
	}
	runner.mu.Unlock()
	if !foundForward {
		t.Fatalf("expected rex -S mac-studio forward open blk-99 command, got %v", runner.commands)
	}

	resumeCmd := sendKey(m, "R")
	pumpCmd(m, resumeCmd)
	if len(daemon.resumedIDs) != 1 || daemon.resumedIDs[0] != "run-interrupted" {
		t.Fatalf("expected ResumeRun called for run-interrupted, got %v", daemon.resumedIDs)
	}
	if m.toastErr || !strings.Contains(m.toastText, "Resumed run run-interrupted") {
		t.Fatalf("expected resume toast, got err=%v text=%q", m.toastErr, m.toastText)
	}

	m.agentCursor = 1
	sendKey(m, "R")
	if len(daemon.resumedIDs) != 1 {
		t.Fatalf("expected ResumeRun NOT called when run has no preserved worktree, got %v", daemon.resumedIDs)
	}
	if !m.toastErr || !strings.Contains(m.toastText, "no preserved worktree") {
		t.Fatalf("expected no preserved worktree error toast, got err=%v text=%q", m.toastErr, m.toastText)
	}
}

func TestFirstRunOnboardingFlowAndPersistence(t *testing.T) {

	tmpDir := t.TempDir()
	homeDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(homeDir, ".claude-alt"), 0o755); err != nil {
		t.Fatalf("mkdir .claude-alt: %v", err)
	}
	t.Setenv("HOME", homeDir)

	cfg := config.DefaultConfig(tmpDir)
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	runner := &fakeRunner{
		paths: map[string]string{
			"rex":    "/usr/local/bin/rex",
			"claude": "/usr/local/bin/claude",
			"agy":    "/usr/local/bin/agy",
		},
	}
	runner.runFn = func(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
		joined := name + " " + strings.Join(args, " ")
		if strings.Contains(joined, "treehouse/main/install.sh") {
			runner.mu.Lock()
			runner.paths["treehouse"] = "/usr/local/bin/treehouse"
			runner.mu.Unlock()
			return []byte("installed treehouse\n"), nil, nil
		}
		return []byte("ok\n"), nil, nil
	}

	m := newModelWithDeps(cfg, st, runner, &fakeDaemon{}, nil)
	m.harnessReg.SetHomeDir(homeDir)
	m.width = 120
	m.height = 36

	if m.onboardingModal == nil {
		t.Fatalf("expected onboardingModal to auto-open when !OnboardingCompleted and 0 projects")
	}
	if m.onboardingModal.step != onboardStepTools {
		t.Fatalf("expected onboarding to start at step 1 (tools), got %v", m.onboardingModal.step)
	}

	step1View := viewRaw(m)
	for _, want := range []string{"1/3 Companion Tools", "rex", "treehouse", "gh-axi", "resource-monitor-axi", "lavish-axi", "no-mistakes", "(required)", "(optional)", "✓", "○", "34;197;94", "234;179;8"} {
		if !strings.Contains(step1View, want) {
			t.Fatalf("expected %q in onboarding step 1 view:\n%s", want, step1View)
		}
	}

	sendKey(m, "j")
	if m.onboardingModal.toolCursor != 1 {
		t.Fatalf("expected toolCursor 1 (treehouse) after j, got %d", m.onboardingModal.toolCursor)
	}
	installCmd := sendKey(m, "i")
	if installCmd == nil {
		t.Fatalf("expected async tea.Cmd from i on missing treehouse")
	}
	if !m.onboardingModal.busy {
		t.Fatalf("expected onboardingModal busy while installing treehouse")
	}
	busyView := viewRaw(m)
	if !strings.Contains(busyView, "Installing treehouse...") {
		t.Fatalf("expected busy installing status in view, got:\n%s", busyView)
	}
	pumpCmd(m, installCmd)
	if m.onboardingModal.busy {
		t.Fatalf("expected onboardingModal not busy after install completes")
	}
	if !m.onboardingModal.tools[1].Installed {
		t.Fatalf("expected treehouse refreshed to Installed=true after async install")
	}
	if !strings.Contains(m.onboardingModal.statusMsg, "Installed treehouse") {
		t.Fatalf("expected statusMsg 'Installed treehouse', got %q (err=%q)", m.onboardingModal.statusMsg, m.onboardingModal.errText)
	}

	sendKey(m, "enter")
	if m.onboardingModal.step != onboardStepHarnesses {
		t.Fatalf("expected Enter to advance to step 2 (harnesses), got %v", m.onboardingModal.step)
	}
	step2View := viewRaw(m)
	for _, want := range []string{"2/3 Harnesses & Accounts", "claude", "claude-alt", "agy", "codex", "pi", "opencode"} {
		if !strings.Contains(step2View, want) {
			t.Fatalf("expected %q in onboarding step 2 view:\n%s", want, step2View)
		}
	}

	secIdx := -1
	for i, h := range m.onboardingModal.harnesses {
		if h.Name == "claude-alt" {
			secIdx = i
			break
		}
	}
	if secIdx < 0 {
		t.Fatalf("expected claude-alt detected in onboarding step 2, got %+v", m.onboardingModal.harnesses)
	}
	m.onboardingModal.harnessCursor = secIdx
	sendKey(m, " ")

	reloadedAfterToggle, err := config.Load(tmpDir)
	if err != nil {
		t.Fatalf("reload config after onboarding harness toggle: %v", err)
	}
	if hc, ok := reloadedAfterToggle.Harnesses["claude-alt"]; !ok || !hc.Disabled {
		t.Fatalf("expected claude-alt toggled disabled in config.yaml, got ok=%v hc=%+v", ok, hc)
	}

	sendKey(m, "backspace")
	if m.onboardingModal.step != onboardStepTools {
		t.Fatalf("expected Backspace on step 2 to return to step 1, got %v", m.onboardingModal.step)
	}
	sendKey(m, "tab")
	if m.onboardingModal.step != onboardStepHarnesses {
		t.Fatalf("expected Tab on step 1 to advance to step 2, got %v", m.onboardingModal.step)
	}
	sendKey(m, "tab")
	if m.onboardingModal.step != onboardStepProject {
		t.Fatalf("expected Tab on step 2 to advance to step 3, got %v", m.onboardingModal.step)
	}
	step3View := viewRaw(m)
	if !strings.Contains(step3View, "3/3 Add Your First Project") || !strings.Contains(step3View, "Directory Explorer") {
		t.Fatalf("expected step 3 view to prompt adding first project via Directory Explorer:\n%s", step3View)
	}

	sendKey(m, "enter")
	if m.onboardingModal != nil {
		t.Fatalf("expected onboardingModal closed after Enter on step 3")
	}
	if m.addProjModal == nil {
		t.Fatalf("expected Directory Explorer (addProjModal) opened immediately after Enter on step 3")
	}
	reloadedDone, err := config.Load(tmpDir)
	if err != nil {
		t.Fatalf("reload config after completing onboarding: %v", err)
	}
	if !reloadedDone.OnboardingCompleted {
		t.Fatalf("expected OnboardingCompleted=true persisted in config.yaml")
	}

	secondModel := newModelWithDeps(reloadedDone, st, runner, &fakeDaemon{}, nil)
	if secondModel.onboardingModal != nil {
		t.Fatalf("expected onboardingModal NOT to auto-open once OnboardingCompleted=true")
	}

	escTmp := t.TempDir()
	escCfg := config.DefaultConfig(escTmp)
	escStore, err := store.Open(escCfg.DBPath(), escCfg.RunsDir())
	if err != nil {
		t.Fatalf("open esc store: %v", err)
	}
	t.Cleanup(func() { _ = escStore.Close() })
	escModel := newModelWithDeps(escCfg, escStore, runner, &fakeDaemon{}, nil)
	if escModel.onboardingModal == nil {
		t.Fatalf("expected onboardingModal open on fresh config")
	}
	sendKey(escModel, "esc")
	if escModel.onboardingModal != nil {
		t.Fatalf("expected Esc to finish onboarding")
	}
	escLoaded, err := config.Load(escTmp)
	if err != nil {
		t.Fatalf("load esc config: %v", err)
	}
	if !escLoaded.OnboardingCompleted {
		t.Fatalf("expected Esc to persist OnboardingCompleted=true")
	}
}

func TestSettingsModalToolsAndUpdatesTab(t *testing.T) {

	m, _, runner, _ := newTestHarnessModel(t)
	runner.mu.Lock()
	runner.paths["rex"] = "/usr/local/bin/rex"
	runner.paths["treehouse"] = "/usr/local/bin/treehouse"
	runner.paths["go"] = "/usr/local/bin/go"
	runner.mu.Unlock()

	runner.runFn = func(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
		joined := name + " " + strings.Join(args, " ")
		switch {
		case name == "npm" && strings.Contains(joined, "install -g gh-axi"):
			runner.mu.Lock()
			runner.paths["gh-axi"] = "/usr/local/bin/gh-axi"
			runner.mu.Unlock()
			return []byte("added gh-axi\n"), nil, nil
		case name == "treehouse" && len(args) == 1 && args[0] == "update":
			return []byte("treehouse updated\n"), nil, nil
		case name == "gh-axi" && len(args) == 1 && args[0] == "update":
			return []byte("gh-axi updated\n"), nil, nil
		case name == "go" && strings.Contains(joined, "github.com/Kareeme246/dispatch/cmd/dispatch@latest"):
			return []byte("updated dispatch\n"), nil, nil
		case name == "curl":
			return nil, []byte("no release"), context.DeadlineExceeded
		default:
			return []byte("ok\n"), nil, nil
		}
	}

	sendKey(m, "s")
	if m.settingsModal == nil {
		t.Fatalf("expected settingsModal open after s")
	}
	if m.settingsModal.tab != settingsTabHarnesses {
		t.Fatalf("expected settingsModal to open on Tab 1 (Harnesses), got %v", m.settingsModal.tab)
	}
	tab1View := viewRaw(m)
	if !strings.Contains(tab1View, "[1 Harnesses]") || !strings.Contains(tab1View, "[2 Tools & Updates]") {
		t.Fatalf("expected both tab headers in Settings modal view:\n%s", tab1View)
	}

	sendKey(m, "e")
	if m.settingsModal.tab != settingsTabTools {
		t.Fatalf("expected e to switch to Tab 2 (Tools & Updates), got %v", m.settingsModal.tab)
	}
	sendKey(m, "q")
	if m.settingsModal.tab != settingsTabHarnesses {
		t.Fatalf("expected q to switch back to Tab 1, got %v", m.settingsModal.tab)
	}
	sendKey(m, "tab")
	if m.settingsModal.tab != settingsTabTools {
		t.Fatalf("expected Tab to switch to Tab 2, got %v", m.settingsModal.tab)
	}

	tab2View := viewRaw(m)
	for _, want := range []string{"dispatch", "rex", "treehouse", "gh-axi", "resource-monitor-axi", "lavish-axi", "no-mistakes", "✓", "○", "34;197;94", "234;179;8"} {
		if !strings.Contains(tab2View, want) {
			t.Fatalf("expected %q in Settings Tab 2 view:\n%s", want, tab2View)
		}
	}

	if m.settingsModal.toolCursor != 0 {
		t.Fatalf("expected initial toolCursor 0 (dispatch), got %d", m.settingsModal.toolCursor)
	}
	selfCmd := sendKey(m, "u")
	if selfCmd == nil || !m.settingsModal.busy {
		t.Fatalf("expected u on dispatch row to start async self-update")
	}
	if !strings.Contains(viewRaw(m), "Updating dispatch...") {
		t.Fatalf("expected 'Updating dispatch...' busy line in view")
	}
	pumpCmd(m, selfCmd)
	if m.settingsModal.busy {
		t.Fatalf("expected busy cleared after self-update")
	}
	if !strings.Contains(m.settingsModal.statusMsg, "Updated dispatch") {
		t.Fatalf("expected Updated dispatch status message, got %q (err=%q)", m.settingsModal.statusMsg, m.settingsModal.errText)
	}

	ghRow := -1
	for i, tool := range m.settingsModal.tools {
		if tool.Name == "gh-axi" {
			ghRow = i + 1
			break
		}
	}
	if ghRow < 0 {
		t.Fatalf("expected gh-axi in settings tools list")
	}
	for m.settingsModal.toolCursor < ghRow {
		sendKey(m, "j")
	}
	installCmd := sendKey(m, "i")
	if installCmd == nil || !m.settingsModal.busy {
		t.Fatalf("expected i on missing gh-axi to start async install")
	}
	pumpCmd(m, installCmd)
	if !m.settingsModal.tools[ghRow-1].Installed {
		t.Fatalf("expected gh-axi refreshed to Installed=true after i")
	}

	updateAllCmd := sendKey(m, "U")
	if updateAllCmd == nil || !m.settingsModal.busy {
		t.Fatalf("expected U to start async UpdateInstalled")
	}
	pumpCmd(m, updateAllCmd)
	if m.settingsModal.busy || m.settingsModal.errText != "" {
		t.Fatalf("expected U to finish cleanly, busy=%v err=%q status=%q", m.settingsModal.busy, m.settingsModal.errText, m.settingsModal.statusMsg)
	}

	foundTreehouseUpdate := false
	foundGhAxiUpdate := false
	runner.mu.Lock()
	for _, c := range runner.commands {
		if c == "treehouse update" {
			foundTreehouseUpdate = true
		}
		if c == "gh-axi update" {
			foundGhAxiUpdate = true
		}
	}
	runner.mu.Unlock()
	if !foundTreehouseUpdate || !foundGhAxiUpdate {
		t.Fatalf("expected treehouse update and gh-axi update commands from U, got %v", runner.commands)
	}

	sendKey(m, "o")
	if m.settingsModal != nil {
		t.Fatalf("expected settingsModal closed when pressing o")
	}
	if m.onboardingModal == nil {
		t.Fatalf("expected onboardingModal launched from Settings Tab 2 via o")
	}
}

func TestNoHeaderBarAndBorderlessLayout(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 36

	lay := m.computeLayout()
	if lay.paneTopY != 0 {
		t.Fatalf("expected paneTopY=0 with no top header bar, got %d", lay.paneTopY)
	}
	if lay.paneOuterH != m.height-1 {
		t.Fatalf("expected body height m.height-1 (%d), got %d", m.height-1, lay.paneOuterH)
	}
	if lay.mainTabY != 0 {
		t.Fatalf("expected mainTabY=0, got %d", lay.mainTabY)
	}
	if lay.projectsListStartY != 2 || lay.agentsListStartY != 2 || lay.issuesListStartY != 2 {
		t.Fatalf("expected list start Y=2 for borderless panes, got proj=%d agents=%d issues=%d", lay.projectsListStartY, lay.agentsListStartY, lay.issuesListStartY)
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
	for _, expected := range []string{"PROJECTS", "[Agents (2)]", "ADDED HOSTS", "[Issues]", "│", "─"} {
		if !strings.Contains(view, expected) {
			t.Fatalf("expected %q in borderless 2-column view:\n%s", expected, view)
		}
	}

	lines := strings.Split(view, "\n")
	if len(lines) != m.height {
		t.Fatalf("expected exact rendered height %d (bodyH + 1 footer), got %d", m.height, len(lines))
	}
}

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
	m.mainTabIdx = 1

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
	if m.mainTabIdx != 0 {
		t.Fatalf("expected Agents tab (0) active, got %d", m.mainTabIdx)
	}

	backCmd := sendKey(m, "q")
	if m.mainTabIdx != 1 {
		t.Fatalf("expected Issues tab (1) active, got %d", m.mainTabIdx)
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
	m.mainTabIdx = 0
	m.agentCursor = 0

	sendKey(m, "enter")
	if m.runDetail == nil {
		t.Fatalf("expected Enter on failed run to open runDetailView")
	}
	if len(daemon.focusedIDs) != 0 {
		t.Fatalf("expected FocusRun NOT called for failed run, got %v", daemon.focusedIDs)
	}

	view := viewText(m)
	for _, want := range []string{
		"gh#509 · alpha",
		"run-fail",
		"feature/gh-509",
		"/tmp/wt-509",
		"debug.jsonl",
		"ERROR",
		"worktree setup failed",
		"checked out cleanly",
		"R resume",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q in runDetailView view:\n%s", want, view)
		}
	}
	if strings.Contains(view, "EVENTS (events.jsonl)") {
		t.Fatalf("expected the events section hidden by default:\n%s", view)
	}
	m.runDetail.showEvents = true
	eventsView := viewText(m)
	for _, want := range []string{"EVENTS (events.jsonl)", "run.started", "Creating worktree for issue 509"} {
		if !strings.Contains(eventsView, want) {
			t.Fatalf("expected %q once the events section is enabled:\n%s", want, eventsView)
		}
	}
	m.runDetail.showEvents = false

	sendKey(m, "j")
	sendKey(m, "k")
	resumeCmd := sendKey(m, "R")
	if m.runDetail != nil {
		t.Fatalf("expected R inside runDetailView to close modal and dispatch resume")
	}
	pumpCmd(m, resumeCmd)
	if len(daemon.resumedIDs) != 1 || daemon.resumedIDs[0] != "run-fail" {
		t.Fatalf("expected ResumeRun called for run-fail from modal, got %v", daemon.resumedIDs)
	}

	m.runs[0].Status = model.RunFailed
	sendKey(m, "enter")
	cleanCmd := sendKey(m, "x")
	if m.runDetail != nil {
		t.Fatalf("expected x inside runDetailView to close modal and trigger cleanup")
	}
	pumpCmd(m, cleanCmd)
	if len(daemon.cleanedIDs) != 1 || daemon.cleanedIDs[0] != "run-fail" {
		t.Fatalf("expected CleanupRun called for run-fail from modal, got %v", daemon.cleanedIDs)
	}

	for _, r := range m.visibleRuns() {
		if r.ID == "run-fail" {
			t.Fatalf("expected run-fail to leave the live Agents list after it was seen and cleaned up")
		}
	}
	selectAgentByID(t, m, "run-unattached")
	sendKey(m, "enter")
	if m.runDetail == nil || m.runDetail.run.ID != "run-unattached" {
		t.Fatalf("expected Enter on run with empty RexSessionID to open runDetailView")
	}
	sendKey(m, "q")
	if m.runDetail != nil {
		t.Fatalf("expected q to close runDetailView")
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

func TestHorizontalChainWizardFullFlowAndCustomModel(t *testing.T) {
	m, daemon, runner, _ := newTestHarnessModel(t)
	m.cfg.Harnesses["claude"] = config.HarnessConfig{
		Binary:  "claude",
		Efforts: []string{"low", "medium", "high"},
	}
	m.harnesses = m.harnessReg.DetectLocal(context.Background())

	runner.runFn = func(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
		if name == "agy" && len(args) == 1 && args[0] == "models" {
			return []byte("live-model-alpha\nlive-model-beta\n"), nil, nil
		}
		return nil, nil, nil
	}

	m.activePane = paneMain
	m.mainTabIdx = 1
	m.issueCursor = 0
	sendKey(m, "d")
	if m.wizard == nil {
		t.Fatalf("expected horizontal chain launcher open on d")
	}

	sendKey(m, "2")
	discCmd := sendKey(m, "1")
	pumpCmd(m, discCmd)

	if m.wizard.currentStep() != stepModel {
		t.Fatalf("expected stepModel, got %v", m.wizard.currentStep())
	}
	modelOpts := m.wizard.optionsForStep(stepModel)
	if len(modelOpts) != 2 || modelOpts[0].Label != "default" || modelOpts[0].Value != "" || modelOpts[1].Value != customModelOption {
		t.Fatalf("expected ONLY default and Custom model... when no models configured/discovered, got %+v", modelOpts)
	}

	chainView := viewText(m)
	for _, want := range []string{
		"Dispatch gh#42 · Implement TUI dashboard",
		"[✓ Task: implement]",
		"[✓ Harness: claude]",
		"[▸ Model]",
		"→",
		"default",
		"Custom model...",
		"dispatch run start",
	} {
		if !strings.Contains(chainView, want) {
			t.Fatalf("expected %q in horizontal chain wizard view:\n%s", want, chainView)
		}
	}
	cliPreview := formatDispatchCLI(m.wizard.previewRequest())
	if strings.Contains(cliPreview, "--model") {
		t.Fatalf("expected live CLI preview to omit --model while default is highlighted, got %q", cliPreview)
	}

	sendKey(m, "2")
	if !m.wizard.editingCustomModel {
		t.Fatalf("expected selecting Custom model... to open inline text input")
	}
	for _, ch := range "my-custom-model-v2" {
		sendKey(m, string(ch))
	}
	customView := viewText(m)
	if !strings.Contains(formatDispatchCLI(m.wizard.previewRequest()), "--model my-custom-model-v2") || !strings.Contains(customView, "--model") || !strings.Contains(customView, "my-custom-model-v2") {
		t.Fatalf("expected live CLI preview to show typed custom model:\n%s", customView)
	}
	sendKey(m, "enter")
	if m.wizard.currentStep() != stepEffort {
		t.Fatalf("expected stepEffort after confirming custom model, got %v", m.wizard.currentStep())
	}

	_ = viewText(m)
	if len(m.wizard.colHits) < 2 {
		t.Fatalf("expected completed column hits recorded for mouse back-navigation, got %+v", m.wizard.colHits)
	}
	var harnessHit *wizardColHit
	for i := range m.wizard.colHits {
		if m.wizard.colHits[i].stepIdx == 1 {
			harnessHit = &m.wizard.colHits[i]
			break
		}
	}
	if harnessHit == nil {
		t.Fatalf("expected completed Harness column hit, got %+v", m.wizard.colHits)
	}
	_, _ = m.Update(tea.MouseClickMsg{
		X:      harnessHit.startX + 1,
		Y:      harnessHit.topY,
		Button: tea.MouseLeft,
	})
	if m.wizard.currentStep() != stepHarness {
		t.Fatalf("expected clicking completed Harness column to jump back to stepHarness, got %v", m.wizard.currentStep())
	}
	agyCmd := sendKey(m, "2")
	if !m.wizard.loadingModel {
		t.Fatalf("expected async model discovery spinner active while loading agy models")
	}
	if m.wizard.req.Model != "" {
		t.Fatalf("expected changing harness to reset previous model, got %q", m.wizard.req.Model)
	}
	pumpCmd(m, agyCmd)
	if m.wizard.loadingModel {
		t.Fatalf("expected loadingModel false after DiscoverModels completes")
	}

	agyOpts := m.wizard.optionsForStep(stepModel)
	if agyOpts[0].Label != "default" || agyOpts[len(agyOpts)-1].Value != customModelOption {
		t.Fatalf("expected default first and Custom model... last, got %+v", agyOpts)
	}
	foundLive := false
	for _, opt := range agyOpts {
		if opt.Value == "live-model-beta" {
			foundLive = true
			break
		}
	}
	if !foundLive {
		t.Fatalf("expected discovered live-model-beta in agy model options, got %+v", agyOpts)
	}

	sendKey(m, "1")
	sendKey(m, "l")
	if m.wizard.currentStep() != stepSubagents {
		t.Fatalf("expected l to confirm effort and advance to stepSubagents, got %v", m.wizard.currentStep())
	}
	sendKey(m, "1")
	if m.wizard.currentStep() != stepTargetHost {
		t.Fatalf("expected picking 0 sub-agents to skip note and go straight to stepTargetHost, got %v", m.wizard.currentStep())
	}
	sendKey(m, "1")
	sendKey(m, "3")
	finalCmd := sendKey(m, "1")
	if m.wizard != nil {
		t.Fatalf("expected wizard closed after final column")
	}
	pumpCmd(m, finalCmd)

	if len(daemon.startedReqs) != 1 {
		t.Fatalf("expected 1 StartRun call, got %d", len(daemon.startedReqs))
	}
	got := daemon.startedReqs[0]
	if got.Task != model.TaskImplement || got.Harness != "agy" || got.Model != "" || got.Subagents != model.SubagentsNone || got.DeliveryMethod != "adversarial" {
		t.Fatalf("unexpected final DispatchRequest: %+v", got)
	}
}

func TestAgentRowWorkingSelectedDoesNotWrapOrClipHeader(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 36
	m.activePane = paneMain
	m.mainTabIdx = 0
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
		topLine := lines[0]
		if !strings.Contains(topLine, "PROJECTS") || !strings.Contains(topLine, "[Agents") || !strings.Contains(topLine, "[Issues]") {
			t.Fatalf("cursor=%d: expected top line to retain PROJECTS/[Agents]/[Issues], got %q", cursor, topLine)
		}
		if cursor == 0 {
			workingRow := lines[2]
			if !strings.Contains(workingRow, "gh#509") {
				t.Fatalf("expected working agent icon and gh#509 on the same line, got line2=%q line3=%q", lines[2], lines[3])
			}
		}
	}
}

func TestSingleFocusHighlightInvariant(t *testing.T) {

	selectBgANSI := bgSequence(lipgloss.Color(colorSelectBg))

	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 36

	for _, tabIdx := range []int{0, 1} {
		m.mainTabIdx = tabIdx
		m.activePane = paneProjects
		lay := m.computeLayout()

		leftView := m.renderProjectsPane(lay)
		mainView := m.renderMainPane(lay)
		if !strings.Contains(leftView, selectBgANSI) {
			t.Fatalf("tab=%d paneProjects: expected selected background in projects pane", tabIdx)
		}
		if strings.Contains(mainView, selectBgANSI) {
			t.Fatalf("tab=%d paneProjects: expected ZERO selected background in unfocused main pane:\n%s", tabIdx, mainView)
		}
		fullView := viewRaw(m)
		bgLines := 0
		for _, line := range strings.Split(fullView, "\n") {
			if strings.Contains(line, selectBgANSI) {
				bgLines++
			}
		}
		if bgLines != 1 {
			t.Fatalf("tab=%d paneProjects: expected exactly 1 highlighted row across entire screen, got %d", tabIdx, bgLines)
		}

		m.activePane = paneMain
		leftView = m.renderProjectsPane(lay)
		mainView = m.renderMainPane(lay)
		if strings.Contains(leftView, selectBgANSI) {
			t.Fatalf("tab=%d paneMain: expected ZERO selected background in unfocused projects pane:\n%s", tabIdx, leftView)
		}
		if !strings.Contains(leftView, "• alpha") || !strings.Contains(leftView, "  [+ Add Project]") {
			t.Fatalf("tab=%d paneMain: expected subtle non-highlighted markers in unfocused projects pane:\n%s", tabIdx, leftView)
		}
		if !strings.Contains(mainView, selectBgANSI) {
			t.Fatalf("tab=%d paneMain: expected selected background in focused main pane", tabIdx)
		}
		fullView = viewRaw(m)
		bgLines = 0
		for _, line := range strings.Split(fullView, "\n") {
			if strings.Contains(line, selectBgANSI) {
				bgLines++
			}
		}
		if bgLines != 1 {
			t.Fatalf("tab=%d paneMain: expected exactly 1 highlighted row across entire screen, got %d", tabIdx, bgLines)
		}
	}
}

func TestWorkspaceTabsMutuallyExclusive(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTabIdx = 0

	agentsView := viewText(m)
	if !strings.Contains(agentsView, "[Agents (2)]") || !strings.Contains(agentsView, "ADDED HOSTS") || !strings.Contains(agentsView, "Editing app.go") {
		t.Fatalf("expected Agents list and ADDED HOSTS sidebar on Agents tab:\n%s", agentsView)
	}
	if strings.Contains(agentsView, "Implement TUI dashboard") || strings.Contains(agentsView, "Add host headroom panel") {
		t.Fatalf("Agents tab must NEVER render Issues list simultaneously:\n%s", agentsView)
	}

	ghCmd := sendKey(m, "e")
	pumpCmd(m, ghCmd)
	if m.mainTabIdx != 1 {
		t.Fatalf("expected Issues tab (1) after e, got %d", m.mainTabIdx)
	}
	issuesView := viewText(m)
	if !strings.Contains(issuesView, "gh#42") || !strings.Contains(issuesView, "Implement TUI dashboard") {
		t.Fatalf("expected source-badged issues on the Issues tab:\n%s", issuesView)
	}
	if strings.Contains(issuesView, "Editing app.go") || strings.Contains(issuesView, "[Linear]") || strings.Contains(issuesView, "[GitHub]") {
		t.Fatalf("Issues tab must not render Agents rows or per-source tabs:\n%s", issuesView)
	}

	sendKey(m, "e")
	if m.mainTabIdx != 0 {
		t.Fatalf("expected e from Issues to wrap back to Agents tab (0), got %d", m.mainTabIdx)
	}
	sendKey(m, "q")
	if m.mainTabIdx != 1 {
		t.Fatalf("expected q from Agents tab (0) to wrap to Issues tab (1), got %d", m.mainTabIdx)
	}
}

func TestIssueDetailModalAndDispatchShortcut(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTabIdx = 1
	m.issueCursor = 0

	detailCmd := sendKey(m, "enter")
	if m.issueDetail == nil {
		t.Fatalf("expected Enter on issue to open issueDetailView")
	}
	if m.wizard != nil {
		t.Fatalf("expected Enter on issue NOT to open dispatch wizard directly")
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
		"@alice",
		"2h ago",
		"ui, p1",
		"https://github.com/acme/alpha/issues/42",
		"DESCRIPTION",
		"2-column workspace TUI",
		"COMMENTS (2)",
		"@bob",
		"keep Agents and Issues on separate tabs",
		"@carol",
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
		t.Fatalf("expected d inside issueDetailView to open Horizontal Chain Dispatch Wizard")
	}
	if m.wizard.issue.ID != "42" {
		t.Fatalf("expected dispatch wizard opened for issue #42, got %q", m.wizard.issue.ID)
	}
	sendKey(m, "esc")
	if m.wizard != nil {
		t.Fatalf("expected esc to close wizard")
	}

	sendKey(m, "d")
	if m.wizard == nil || m.wizard.issue.ID != "42" {
		t.Fatalf("expected d on highlighted issue to open Horizontal Chain Dispatch Wizard directly")
	}
	sendKey(m, "esc")

	sendKey(m, "enter")
	if m.issueDetail == nil {
		t.Fatalf("expected cached Enter on issue to reopen issueDetailView")
	}
	if m.issueDetail.loading {
		t.Fatalf("expected cached issue detail to display immediately without re-fetching")
	}
	sendKey(m, "q")
	if m.issueDetail != nil {
		t.Fatalf("expected q to close issueDetailView")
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
		"Project Info · alpha",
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
	sendKey(m, "enter")
	if m.projectInfo != nil {
		t.Fatalf("expected Enter to close projectInfoView")
	}

	m.activePane = paneMain
	m.mainTabIdx = 0
	m.agentCursor = 0
	sendKey(m, "i")
	if m.runDetail == nil || m.runDetail.run.ID != "run-1" {
		t.Fatalf("expected i on highlighted agent to open runDetailView")
	}
	runView := viewText(m)
	if !strings.Contains(runView, "debug.jsonl") || strings.Contains(runView, "EVENTS (events.jsonl)") {
		t.Fatalf("expected debug.jsonl shown and the events section hidden in runDetailView:\n%s", runView)
	}
	sendKey(m, "esc")
	if m.runDetail != nil {
		t.Fatalf("expected esc to close runDetailView")
	}

	m.activePane = paneMain
	m.mainTabIdx = 1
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

func TestFocusViewsRenderInWorkspaceTabAndReleaseMouse(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 36
	m.activePane = paneMain
	m.mainTabIdx = 1
	pumpCmd(m, m.loadIssuesCmd())
	if m.View().MouseMode != tea.MouseModeCellMotion {
		t.Fatalf("expected mouse capture enabled on the list view")
	}

	sendKey(m, "enter")
	if m.issueDetail == nil {
		t.Fatalf("expected Enter on issue to open the issue focus view")
	}
	if m.View().MouseMode != tea.MouseModeNone {
		t.Fatalf("expected mouse capture released while a focus view is open so text is selectable")
	}
	view := viewText(m)
	lines := strings.Split(view, "\n")
	if len(lines) != m.height {
		t.Fatalf("expected exact height %d, got %d:\n%s", m.height, len(lines), view)
	}
	top := lines[0]
	for _, want := range []string{"PROJECTS", "[Agents", "[Issues]", "Issue #42"} {
		if !strings.Contains(top, want) {
			t.Fatalf("expected focus view inside the two-column layout with %q on the tab line, got %q", want, top)
		}
	}
	if !strings.Contains(view, "alpha") || !strings.Contains(view, "DESCRIPTION") {
		t.Fatalf("expected projects sidebar and issue body side by side:\n%s", view)
	}

	sendKey(m, "esc")
	if m.hasFocusView() || m.View().MouseMode != tea.MouseModeCellMotion {
		t.Fatalf("expected esc to return to the issue list and recapture the mouse")
	}
	if m.mainTabIdx != 1 {
		t.Fatalf("expected esc to stay on the GitHub tab, got %d", m.mainTabIdx)
	}

	sendKey(m, "enter")
	sendKey(m, "e")
	if m.hasFocusView() {
		t.Fatalf("expected tab navigation to leave the focus view")
	}
	if m.mainTabIdx != 0 {
		t.Fatalf("expected e to move to the next tab after leaving the focus view, got %d", m.mainTabIdx)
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

func TestSeenTerminalRunsLeaveAgentsListUntilReactivated(t *testing.T) {
	m, _, _, st := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTabIdx = 0
	m.filterAgentsByProject = false
	m.upsertRun(model.Run{ID: "run-done", Project: "alpha", Source: "github", IssueID: "7", Status: model.RunFailed, ErrorMsg: "boom"})

	selectAgentByID(t, m, "run-done")
	sendKey(m, "enter")
	if m.runDetail == nil || m.runDetail.run.ID != "run-done" {
		t.Fatalf("expected Enter on an unseen failed run to show its details")
	}
	if !strings.Contains(viewText(m), "boom") {
		t.Fatalf("expected the failure to be visible while the run view is open")
	}
	sendKey(m, "esc")
	for _, r := range m.visibleRuns() {
		if r.ID == "run-done" {
			t.Fatalf("expected a seen failed run to leave the live Agents list")
		}
	}

	reopened := newModelWithDeps(m.cfg, st, &fakeRunner{}, &fakeDaemon{}, issues.NewRegistry())
	reopened.filterAgentsByProject = false
	reopened.runs = append([]model.Run(nil), m.runs...)
	for _, r := range reopened.visibleRuns() {
		if r.ID == "run-done" {
			t.Fatalf("expected seen runs to stay hidden after the TUI restarts")
		}
	}

	m.upsertRun(model.Run{ID: "run-done", Project: "alpha", Status: model.RunWorking})
	m.upsertRun(model.Run{ID: "run-done", Project: "alpha", Status: model.RunFailed, ErrorMsg: "boom again"})
	found := false
	for _, r := range m.visibleRuns() {
		found = found || r.ID == "run-done"
	}
	if !found {
		t.Fatalf("expected a resumed run that fails again to reappear until seen")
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
	m.mainTabIdx = 0
	pumpCmd(m, sendKey(m, "e"))

	if len(m.issues) != 4 {
		t.Fatalf("expected issues from both sources merged into one list, got %d", len(m.issues))
	}
	view := viewText(m)
	if strings.Contains(view, "GitHub + Tracker") || strings.Contains(view, "· GitHub") {
		t.Fatalf("expected no source names in the tab header; sources become tabs later:\n%s", view)
	}
	for _, want := range []string{"[Issues]", "gh#42", "tracker#T-9", "Tracker sourced issue"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q on the merged Issues tab:\n%s", want, view)
		}
	}
	sendKey(m, "G")
	if m.issues[m.issueCursor].Source != "tracker" {
		t.Fatalf("expected the merged list to carry each issue's source, got %+v", m.issues[m.issueCursor])
	}
}

func TestAddedHostsSitAtTheBottomOfTheSidebar(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.hosts = []model.HostMetrics{
		{Alias: "local", Verdict: "free", CPUPct: 12, MemPct: 40},
		{Alias: "pro16", Verdict: "busy", CPUPct: 80, MemPct: 70, ActiveRuns: 1},
	}
	lines := strings.Split(viewText(m), "\n")
	footer := len(lines) - 1
	tail := strings.Join(lines[footer-6:footer], "\n")
	for _, want := range []string{"ADDED HOSTS", "local", "CPU 12% MEM 40% · 0 runs", "pro16", "busy", "CPU 80% MEM 70% · 1 run"} {
		if !strings.Contains(tail, want) {
			t.Fatalf("expected %q bottom-aligned in the sidebar, got:\n%s", want, tail)
		}
	}
	if !strings.Contains(lines[footer-2], "1 run") || !strings.Contains(lines[footer-1], "[+ Add Host]") {
		t.Fatalf("expected the hosts then [+ Add Host] directly above the footer, got %q / %q", lines[footer-2], lines[footer-1])
	}
}

func TestSidebarAddHostPicksADiscoveredMachine(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.activePane = paneProjects
	sendKey(m, "G")
	if m.projectCursor != m.sidebarAddHostIdx() {
		t.Fatalf("expected G in the sidebar to land on [+ Add Host], got cursor %d", m.projectCursor)
	}
	if !strings.Contains(viewText(m), "▸ [+ Add Host]") {
		t.Fatalf("expected [+ Add Host] highlighted in the sidebar")
	}
	sendKey(m, "enter")
	if m.addHostModal == nil || m.addHostModal.step != hostStepPick {
		t.Fatalf("expected Enter on [+ Add Host] to open the machine picker")
	}
	m.Update(hostsDiscoveredMsg{candidates: []hosts.Candidate{
		{Alias: "gpu-box", Endpoint: "ssh://gpu-box.example.ts.net", Source: "Tailscale", Detail: "linux · online", NeedsRexSetup: true},
	}})
	view := viewText(m)
	if !strings.Contains(view, "gpu-box") || !strings.Contains(view, "Enter an address manually") {
		t.Fatalf("expected discovered machines and the manual option in the picker:\n%s", view)
	}
	sendKey(m, "enter")
	if m.addHostModal.step != hostStepProjectsRoot || m.addHostModal.aliasInput.Value() != "gpu-box" || m.addHostModal.endpointInput.Value() != "ssh://gpu-box.example.ts.net" || !m.addHostModal.setupRex {
		t.Fatalf("expected picking a machine to prefill its name and address and go to confirm, got step=%v alias=%q endpoint=%q", m.addHostModal.step, m.addHostModal.aliasInput.Value(), m.addHostModal.endpointInput.Value())
	}
	sendKey(m, "esc")
	if m.addHostModal.step != hostStepPick {
		t.Fatalf("expected Esc on confirm to return to the picker for a picked machine, got %v", m.addHostModal.step)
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
	m.mainTabIdx = 0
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
	if !strings.Contains(viewText(m), "o jump to block") {
		t.Fatalf("expected the footer hint to follow the rebinding:\n%s", viewText(m))
	}
	m.width = 140
	m.height = 40
	sendKey(m, "?")
	help := viewText(m)
	if !strings.Contains(help, "Jump to the agent's Rex block") || !strings.Contains(help, "keys.toml") {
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
		t.Fatalf("esc from main should go to Projects first")
	}
	sendKey(m, "esc")
	if !m.inOverview() || m.selectedProjectName != "" {
		t.Fatalf("esc on Projects should clear the project selection, got %q", m.selectedProjectName)
	}

	view := viewText(m)
	for _, want := range []string{"AGENTS", "3 agents running on 2 projects", "gh#42", "alpha · Editing app.go", "beta · Queued"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected overview to contain %q, got:\n%s", want, view)
		}
	}
	for _, unwanted := range []string{"[Issues]", "[Agents"} {
		if strings.Contains(view, unwanted) {
			t.Fatalf("overview must not show the %q tab, got:\n%s", unwanted, view)
		}
	}
	if lay := m.computeLayout(); len(lay.tabs) != 0 {
		t.Fatalf("expected no clickable tabs in the overview, got %d", len(lay.tabs))
	}

	sendKey(m, "l")
	if m.activePane != paneMain {
		t.Fatalf("expected l to move from Projects into the agent list")
	}
	sendKey(m, "e")
	if !m.isAgentsTab() {
		t.Fatalf("tab keys must not leave the overview")
	}
	sendKey(m, "d")
	if !strings.Contains(m.toastText, "Select a project") {
		t.Fatalf("expected d in the overview to ask for a project, got %q", m.toastText)
	}

	lay := m.computeLayout()
	_, _ = m.Update(tea.MouseClickMsg{X: lay.mainX + 4, Y: lay.agentsListStartY + 3, Button: tea.MouseLeft})
	if m.agentCursor != 1 {
		t.Fatalf("expected a click on the second agent's subheading to select it, got cursor %d", m.agentCursor)
	}
	pumpCmd(m, sendKey(m, "enter"))
	if len(daemon.focusedIDs) != 1 || daemon.focusedIDs[0] != "run-2" {
		t.Fatalf("expected enter in the overview to jump to run-2, got %v", daemon.focusedIDs)
	}

	m.activePane = paneProjects
	m.projectCursor = 2
	sendKey(m, "enter")
	if m.inOverview() || m.selectedProjectName != "beta" || !strings.Contains(viewText(m), "[Issues]") {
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

func TestJumpToastSaysWhenTheTabWasBroughtHere(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	_, _ = m.Update(runFocusedMsg{runID: "run-1", broughtHere: true})
	if !strings.Contains(m.toastText, "in this session") || m.toastErr {
		t.Fatalf("expected a toast saying the tab moved here, got %q err=%v", m.toastText, m.toastErr)
	}
}
