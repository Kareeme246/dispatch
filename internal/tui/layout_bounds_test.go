package tui

import (
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
	xansi "github.com/charmbracelet/x/ansi"
)

var layoutSizes = []struct {
	name string
	w, h int
}{
	{"wide", 120, 36},
	{"standard", 80, 24},
	{"minimum-ish", 60, 20},
	{"minimum", 60, 14},
	{"unfolded", 84, 40},
	{"phone", 46, 42},
	{"phone-keyboard", 46, 18},
	{"phone-large-text", 34, 28},
	{"phone-landscape", 96, 17},
	{"phone-landscape-keyboard", 96, 8},
	{"smallest", 32, 8},
	{"below-width", 31, 12},
	{"below-both", 30, 7},
}

func guardRuns() []model.Run {
	started := time.Now().Add(-5 * time.Minute)
	return []model.Run{
		{
			ID:             "run-guard-1",
			Project:        "alpha",
			Source:         "github",
			IssueID:        "42",
			IssueTitle:     "A long issue title used to exercise wrapping in the guard views",
			Task:           model.TaskDesignImplement,
			DesignHook:     "plan",
			Harness:        "claude",
			Model:          "opus",
			AssignedHost:   "local",
			Status:         model.RunFailed,
			StatusMsg:      "failed during checks",
			ErrorMsg:       "agent exited with code 1",
			LastOutputTail: "fatal: something went wrong\nsignal: killed",
			WorktreePath:   "/tmp/wt/run-guard-1",
			StartedAt:      &started,
		},
		{
			ID:           "run-guard-2",
			Project:      "alpha",
			Source:       "github",
			IssueID:      "43",
			IssueTitle:   "Another issue",
			Task:         model.TaskImplement,
			Harness:      "claude",
			AssignedHost: "mac-studio",
			Status:       model.RunWorking,
			StatusMsg:    "Editing files",
		},
	}
}

func guardModel(t *testing.T) *Model {
	t.Helper()
	m, daemon, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 36
	daemon.snapshot.Hosts = []model.HostMetrics{
		{Alias: "local", Host: "local", IsLocal: true, Verdict: "free", CPUPct: 18, MemPct: 45, ActiveRuns: 1},
		{Alias: "mac-studio", Host: "mac-studio.ts.net", Verdict: "busy", CPUPct: 62, MemPct: 71, ActiveRuns: 1},
		{Alias: "offline-box", Host: "offline-box.ts.net", Verdict: "unreachable", Reason: "unreachable", CPUPct: 0, MemPct: 0},
		{Alias: "configured-box", Host: "configured-box", Verdict: "unknown", Reason: "configured (rex)", CPUPct: 0, MemPct: 0},
	}
	for i := 4; i < 12; i++ {
		daemon.snapshot.Hosts = append(daemon.snapshot.Hosts, model.HostMetrics{Alias: "extra-host", Verdict: "busy"})
	}
	daemon.snapshot.Runs = guardRuns()
	m.applySnapshot(&daemon.snapshot)
	m.selectProjectByName("alpha")
	return m
}

func guardProject(m *Model) model.Project {
	proj, _ := m.selectedProject()
	return proj
}

func guardIssueEditor(m *Model) *issueEditorModal {
	prov := &fakeCreatableProvider{
		name:        model.SourceGitHub,
		displayName: "GitHub",
		available:   true,
		schema:      issues.DefaultGitHubCreateSchema(),
	}
	return newIssueEditorModal(guardProject(m), []issues.Provider{prov}, model.SourceGitHub)
}

func guardPruneModal() *pruneModal {
	p := newPruneModal()
	p.loading = false
	p.preview = &ipc.PruneResult{
		DryRun:    true,
		OlderThan: "7d",
		Runs: []ipc.PrunedRunItem{
			{ID: "run-old-1", Project: "alpha", Status: model.RunFinished, Host: "local", WorktreePath: "/tmp/wt-1", WorktreeReturned: true, LocalBytes: 2048},
		},
		Pools: []worktree.PoolPruneResult{
			{Host: "local", Reachable: true, Candidates: 1, Removed: 1, Summary: "would prune 1 stale worktree"},
			{Host: "pro16", Reachable: false, Error: "connection refused"},
		},
		Skipped:        []ipc.PruneSkippedItem{{ID: "run-skip", Project: "alpha", Reason: "dirty worktree"}},
		DaemonLog:      ipc.PruneLogResult{ReclaimedBytes: 4096},
		ReclaimedBytes: 6144,
	}
	return p
}

type layoutCase struct {
	name  string
	setup func(t *testing.T, m *Model)
}

func layoutCases() []layoutCase {
	return []layoutCase{
		{name: "overview-history", setup: func(_ *testing.T, m *Model) {
			m.clearProjectSelection()
			m.activePane = paneMain
			m.mainTab = tabHistory
		}},
		{name: "trace", setup: func(t *testing.T, m *Model) {
			m.activePane = paneMain
			m.mainTab = tabHistory
			readTrace(t, m, "t")
		}},
		{name: "agents", setup: func(_ *testing.T, m *Model) {
			m.activePane = paneMain
			m.mainTab = tabAgents
		}},
		{name: "issues", setup: func(_ *testing.T, m *Model) {
			m.activePane = paneMain
			m.mainTab = tabIssues
		}},
		{name: "sidebar", setup: func(_ *testing.T, m *Model) {
			m.activePane = paneProjects
		}},
		{name: "wizard-task", setup: func(_ *testing.T, m *Model) {
			proj := guardProject(m)
			m.wizard = newDispatchWizard(m.cfg, proj, model.Issue{Source: model.SourceGitHub, ID: "42", Title: "Guard wizard"}, m.harnesses, m.hosts, m.harnessReg)
			m.wizard.stepIdx = 0
			m.wizard.syncCursorForCurrentStep()
		}},
		{name: "wizard-context", setup: func(_ *testing.T, m *Model) {
			proj := guardProject(m)
			m.wizard = newDispatchWizard(m.cfg, proj, model.Issue{Source: model.SourceGitHub, ID: "42", Title: "Guard wizard"}, m.harnesses, m.hosts, m.harnessReg)
			m.wizard.stepIdx = 2
			m.wizard.steps = stepsForTask(model.TaskDesignImplement)
			m.wizard.syncCursorForCurrentStep()
		}},
		{name: "run-detail", setup: func(_ *testing.T, m *Model) {
			m.openRunDetail(guardRuns()[0], "rex block gone")
			m.runDetail.showDebug = true
		}},
		{name: "issue-detail", setup: func(_ *testing.T, m *Model) {
			m.issues = append([]model.Issue(nil), m.issues...)
			if len(m.issues) > 0 {
				m.openSelectedIssueDetail()
			}
		}},
		{name: "project-info", setup: func(_ *testing.T, m *Model) {
			m.openProjectInfo(guardProject(m))
		}},
		{name: "settings-harnesses", setup: func(_ *testing.T, m *Model) {
			m.openSettings()
			m.settingsModal.tab = settingsTabHarnesses
		}},
		{name: "settings-tools", setup: func(_ *testing.T, m *Model) {
			m.openSettings()
			m.settingsModal.tab = settingsTabTools
		}},
		{name: "settings-connectors", setup: func(_ *testing.T, m *Model) {
			m.openSettings()
			m.settingsModal.tab = settingsTabConnectors
			for i, item := range m.settingsModal.connectors.items {
				if item.name == model.SourceLinear {
					m.settingsModal.connectors.cursor = i
				}
			}
		}},
		{name: "settings-workflow", setup: func(_ *testing.T, m *Model) {
			m.openSettings()
			m.settingsModal.tab = settingsTabWorkflow
		}},
		{name: "settings-about", setup: func(_ *testing.T, m *Model) {
			m.openSettings()
			m.settingsModal.tab = settingsTabAbout
		}},
		{name: "settings-project", setup: func(_ *testing.T, m *Model) {
			m.openSettings()
			m.settingsModal.tab = settingsTabProject
		}},
		{name: "settings-add-harness", setup: func(_ *testing.T, m *Model) {
			m.openSettings()
			m.settingsModal.adding = true
		}},
		{name: "settings-connectors-form", setup: func(_ *testing.T, m *Model) {
			m.openSettings()
			m.settingsModal.tab = settingsTabConnectors
			m.settingsModal.connectors.editMode = connectorEditLinearAPIKey
		}},
		{name: "prune", setup: func(_ *testing.T, m *Model) {
			m.pruneModal = guardPruneModal()
			m.pruneModal.saveProgress = true
		}},
		{name: "issue-editor", setup: func(_ *testing.T, m *Model) {
			m.issueEditor = guardIssueEditor(m)
		}},
		{name: "add-project", setup: func(t *testing.T, m *Model) {
			m.addProjModal = newAddProjectModalAt(m.runner, m.store, t.TempDir())
		}},
		{name: "add-project-manual", setup: func(t *testing.T, m *Model) {
			m.addProjModal = newAddProjectModalAt(m.runner, m.store, t.TempDir())
			m.addProjModal.manualMode = true
		}},
		{name: "add-host-pick", setup: func(_ *testing.T, m *Model) {
			m.addHostModal = newRegisterHostModal(m.hostsMgr)
			m.addHostModal.discovering = false
		}},
		{name: "add-host-alias", setup: func(_ *testing.T, m *Model) {
			m.addHostModal = newRegisterHostModal(m.hostsMgr)
			m.addHostModal.discovering = false
			m.addHostModal.step = hostStepAlias
			m.addHostModal.focusCurrentInput()
		}},
		{name: "add-host-endpoint", setup: func(_ *testing.T, m *Model) {
			m.addHostModal = newRegisterHostModal(m.hostsMgr)
			m.addHostModal.discovering = false
			m.addHostModal.step = hostStepEndpoint
			m.addHostModal.focusCurrentInput()
		}},
		{name: "add-host-root", setup: func(_ *testing.T, m *Model) {
			m.addHostModal = newRegisterHostModal(m.hostsMgr)
			m.addHostModal.discovering = false
			m.addHostModal.step = hostStepProjectsRoot
			m.addHostModal.focusCurrentInput()
		}},
		{name: "onboarding-tools", setup: func(_ *testing.T, m *Model) {
			m.onboardingModal = newOnboardingModal(m.cfg, m.toolMgr, m.harnessReg)
			m.onboardingModal.step = onboardStepTools
		}},
		{name: "onboarding-harnesses", setup: func(_ *testing.T, m *Model) {
			m.onboardingModal = newOnboardingModal(m.cfg, m.toolMgr, m.harnessReg)
			m.onboardingModal.step = onboardStepHarnesses
		}},
		{name: "onboarding-project", setup: func(_ *testing.T, m *Model) {
			m.onboardingModal = newOnboardingModal(m.cfg, m.toolMgr, m.harnessReg)
			m.onboardingModal.step = onboardStepProject
		}},
		{name: "close-confirm", setup: func(_ *testing.T, m *Model) {
			m.closeConfirm = newCloseConfirmModal(model.Run{
				ID: "run-close", Project: "alpha", Source: "github", IssueID: "42",
				Status: model.RunParked, StopReason: model.StopReasonProcessCrashed,
				WorktreePath: "/tmp/wt/run-close",
			}, "uncommitted changes")
		}},
		{name: "release-confirm", setup: func(_ *testing.T, m *Model) {
			m.releaseConfirm = &releaseConfirmModal{run: model.Run{
				ID: "run-release", Project: "alpha", Source: "github", IssueID: "42",
				IssueTitle: "Await merge", Status: model.RunAwaitingMerge,
				PRNumber: 12, MergePolicy: model.MergeHuman, WorktreePath: "/tmp/wt/run-release",
			}}
		}},
		{name: "send-message", setup: func(_ *testing.T, m *Model) {
			m.sendMessage = &sendMessageModal{
				run:     model.Run{Project: strings.Repeat("long-project-", 8), Source: "github", IssueID: "42", Harness: "claude"},
				input:   newFormTextarea("Type a message", 0, 0, messageFieldRows),
				errText: strings.Repeat("could not confirm that the message reached the agent; ", 8),
			}
			m.sendMessage.input.SetValue(strings.Repeat("a long line that wraps ", 30))
		}},
		{name: "messages", setup: func(_ *testing.T, m *Model) {
			m.messages = messageLog{
				{text: "first message"},
				{text: "a very long message that should wrap inside the messages overlay without crossing the border", isErr: true},
			}
			m.messagesOverlay = &messagesOverlay{cursor: 1}
		}},
		{name: "agents-waiting", setup: func(_ *testing.T, m *Model) {
			m.activePane, m.mainTab = paneMain, tabAgents
			pushRuns(m, append(guardRuns(), permissionRun("run-ask", "OFF-21", testPrompt, "h1", time.Minute), boardRun("run-board", time.Hour))...)
		}},
		{name: "needs-you-card", setup: func(_ *testing.T, m *Model) {
			m.activePane, m.mainTab = paneMain, tabAgents
			pushRuns(m, permissionRun("run-ask", "OFF-21", testPrompt, "h1", time.Minute))
			m.focusInbox()
		}},
		{name: "trace-runs", setup: func(t *testing.T, m *Model) {
			for _, r := range weekOfRuns() {
				addTracedRun(t, m.store, r)
			}
			m.loadRunsFromStore()
			m.activePane, m.mainTab = paneMain, tabHistory
			m.clampAgentCursor()
			readTrace(t, m, "t")
		}},
		{name: "palette", setup: func(_ *testing.T, m *Model) {
			m.activePane, m.mainTab = paneMain, tabAgents
			sendKey(m, "ctrl+p")
		}},
		{name: "settings-sandbox-form", setup: func(_ *testing.T, m *Model) {
			m.openSettings()
			m.settingsModal.tab = settingsTabWorkflow
			sendKey(m, "f")
		}},
		{name: "toast", setup: func(_ *testing.T, m *Model) {
			m.setToast("Dispatch failed: the host mac-studio is not reachable over Rex right now", true)
		}},
		{name: "help", setup: func(_ *testing.T, m *Model) {
			m.showHelp = true
		}},
	}
}

func TestFullRenderBoundsAcrossStatesAndModals(t *testing.T) {
	cases := layoutCases()
	for _, sz := range layoutSizes {
		t.Run(sz.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					m := guardModel(t)
					m.width = sz.w
					m.height = sz.h
					tc.setup(t, m)
					out := m.View().Content
					lines := strings.Split(out, "\n")
					if len(lines) != sz.h {
						t.Fatalf("%dx%d: expected %d lines, got %d:\n%s", sz.w, sz.h, sz.h, len(lines), out)
					}
					for i, line := range lines {
						if w := lipgloss.Width(line); w > sz.w {
							t.Fatalf("%dx%d: line %d width %d exceeds %d: %q", sz.w, sz.h, i, w, sz.w, line)
						}
					}
					if sz.w < minTerminalWidth || sz.h < minTerminalHeight {
						plain := xansi.Strip(out)
						if !strings.Contains(plain, "terminal too small") || !strings.Contains(plain, "32x8") {
							t.Fatalf("%dx%d: expected terminal too small copy:\n%s", sz.w, sz.h, plain)
						}
						if strings.Contains(plain, "projects") && strings.Contains(plain, "hosts") {
							t.Fatalf("%dx%d: below minimum should not render dashboard/modal content:\n%s", sz.w, sz.h, plain)
						}
					}
				})
			}
		})
	}
}
