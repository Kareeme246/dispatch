package tui

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/hosts"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/tools"
)

func TestDispatchWizardKeepsRequestAndRestoresOnFailureThenRetries(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabIssues
	m.issueCursor = 0
	daemon.startErr = errors.New("validation: project is missing")

	sendKey(m, "d")
	sendKey(m, "1")
	sendKey(m, "2")
	sendKey(m, "enter")
	sendKey(m, "1")
	sendKey(m, "1")
	sendKey(m, "3")
	sendKey(m, "1")
	sendKey(m, "1")
	sendKey(m, "2")
	if m.wizard == nil || m.wizard.currentStep() != stepConfirm {
		t.Fatal("expected last answer to open the explicit confirm step")
	}
	lastStep := m.wizard.currentStep()
	finalCmd := sendKey(m, "y")
	if m.wizard == nil || !m.wizard.submitting {
		t.Fatal("expected wizard to stay open while dispatch is pending")
	}
	if view := viewText(m); !strings.Contains(view, "Starting run...") {
		t.Fatalf("expected Starting run... while pending:\n%s", view)
	}
	pumpCmd(m, finalCmd)

	if m.wizard == nil {
		t.Fatal("expected wizard to survive a failed dispatch")
	}
	if m.wizard.currentStep() != lastStep {
		t.Fatalf("expected wizard to stay on %q, got %q", m.wizard.stepTitle(lastStep), m.wizard.stepTitle(m.wizard.currentStep()))
	}
	if m.wizard.submitting {
		t.Fatal("expected submitting cleared after failed dispatch")
	}
	if !strings.Contains(m.wizard.submitErr, "Dispatch failed: validation: project is missing") {
		t.Fatalf("unexpected submit error %q", m.wizard.submitErr)
	}
	if strings.Contains(strings.ToLower(m.wizard.submitErr), "daemon unavailable") {
		t.Fatalf("validation error must not mention daemon availability: %q", m.wizard.submitErr)
	}
	if !strings.Contains(viewText(m), "Dispatch failed: validation: project is missing") {
		t.Fatalf("expected inline dispatch failure in wizard:\n%s", viewText(m))
	}
	if len(daemon.startedReqs) != 1 || daemon.startedReqs[0].Task != model.TaskDesign {
		t.Fatalf("expected original request to be retried later, got %+v", daemon.startedReqs)
	}
	if len(m.runs) == 0 {
		t.Fatal("unexpected empty runs")
	}

	daemon.startErr = nil
	pumpCmd(m, sendKey(m, "y"))
	if m.wizard != nil {
		t.Fatal("expected wizard closed after retry succeeded")
	}
	if len(daemon.startedReqs) != 2 {
		t.Fatalf("expected retry to send request again, got %d", len(daemon.startedReqs))
	}
}

func TestDispatchWizardMentionsDaemonAvailabilityOnlyForConnectionErrors(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabIssues
	m.issueCursor = 0
	daemon.startErr = &net.OpError{Op: "dial", Net: "unix", Err: errors.New("connect daemon socket /tmp/dispatch.sock: connection refused")}

	sendKey(m, "d")
	sendKey(m, "1")
	sendKey(m, "2")
	sendKey(m, "enter")
	sendKey(m, "1")
	sendKey(m, "1")
	sendKey(m, "3")
	sendKey(m, "1")
	sendKey(m, "1")
	sendKey(m, "2")
	pumpCmd(m, sendKey(m, "y"))

	if m.wizard == nil || !strings.Contains(m.wizard.submitErr, "daemon unavailable") {
		t.Fatalf("expected daemon availability wording for connection error, got wizard=%v err=%q", m.wizard != nil, m.wizard.submitErr)
	}
}

func TestAddProjectBusyEscCancelsAndIgnoresStaleResult(t *testing.T) {
	m, _, runner, _ := newTestHarnessModel(t)
	started := make(chan struct{})
	finished := make(chan tea.Msg, 1)
	runner.runFn = func(ctx context.Context, _ string, name string, _ ...string) ([]byte, []byte, error) {
		close(started)
		<-ctx.Done()
		return nil, nil, ctx.Err()
	}

	m.addProjModal = newAddProjectModalAt(m.runner, m.store, t.TempDir())
	m.addProjModal.manualMode = true
	m.addProjModal.input.SetValue("/tmp/some/repo")
	cmd := m.addProjModal.submitPathCmd(m.addProjModal.input.Value())
	if cmd == nil || !m.addProjModal.busy {
		t.Fatal("expected inspect request to be busy")
	}
	go func() { finished <- cmd() }()
	<-started

	if view := viewText(m); !strings.Contains(view, "esc cancel") || strings.Contains(view, "↵ add project") {
		t.Fatalf("expected busy add project to replace the action with working status and wired esc cancel:\n%s", view)
	}
	sendKey(m, "esc")
	if m.addProjModal == nil || m.addProjModal.busy {
		t.Fatal("expected Esc to cancel add-project inspection without closing the modal")
	}
	msg := <-finished
	m.Update(msg)
	if m.addProjModal == nil {
		t.Fatal("stale cancelled inspect result closed the modal")
	}
	if m.addProjModal.errText != "" {
		t.Fatalf("stale cancelled result leaked error %q", m.addProjModal.errText)
	}
}

func TestOnboardingAndSettingsBusyEscCancelRequest(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.onboardingModal = newOnboardingModal(m.cfg, m.toolMgr, m.harnessReg)
	ctx, seq := m.onboardingModal.req.begin(5 * time.Minute)
	m.onboardingModal.busy = true
	m.onboardingModal.busyText = "Installing rex..."
	sendKey(m, "esc")
	if m.onboardingModal.busy {
		t.Fatal("expected onboarding Esc to cancel busy action")
	}
	if ctx.Err() == nil {
		t.Fatal("expected onboarding cancel context to be cancelled")
	}
	m.Update(toolActionDoneMsg{source: "onboarding", action: "install", seq: seq, err: errors.New("stale")})
	if m.onboardingModal.busy || strings.Contains(m.onboardingModal.errText, "stale") {
		t.Fatalf("stale onboarding result applied: busy=%v err=%q", m.onboardingModal.busy, m.onboardingModal.errText)
	}

	m.onboardingModal = nil
	sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatal("expected settings modal")
	}
	ctx2, seq2 := m.settingsModal.req.begin(5 * time.Minute)
	m.settingsModal.busy = true
	m.settingsModal.busyText = "Updating dispatch..."
	sendKey(m, "esc")
	if m.settingsModal.busy {
		t.Fatal("expected settings Esc to cancel busy action")
	}
	if ctx2.Err() == nil {
		t.Fatal("expected settings cancel context to be cancelled")
	}
	m.Update(toolActionDoneMsg{source: "settings", action: "update", seq: seq2, err: errors.New("stale")})
	if m.settingsModal.busy || strings.Contains(m.settingsModal.errText, "stale") {
		t.Fatalf("stale settings result applied: busy=%v err=%q", m.settingsModal.busy, m.settingsModal.errText)
	}
}

func TestPruneApplyBusyEscCancelsAndHidesToggles(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.width, m.height = 120, 40
	m.activePane = paneMain
	_, openCmd := m.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
	pumpCmd(m, openCmd)
	if m.pruneModal == nil || m.pruneModal.preview == nil {
		t.Fatal("expected prune preview")
	}
	_, applyCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if applyCmd == nil || !m.pruneModal.applying {
		t.Fatal("expected prune apply to start")
	}
	view := viewText(m)
	if strings.Contains(view, "[x]") || strings.Contains(view, "Force-return") {
		t.Fatalf("expected toggles hidden while applying:\n%s", view)
	}
	if !strings.Contains(view, "esc cancel") || strings.Contains(view, "↵ prune") {
		t.Fatalf("expected wired esc cancel status while applying:\n%s", view)
	}
	oldSeq := m.pruneModal.seq
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.pruneModal == nil || m.pruneModal.applying {
		t.Fatal("expected Esc to cancel prune apply and keep the preview modal")
	}
	if !strings.Contains(m.pruneModal.statusMsg, "Prune canceled") {
		t.Fatalf("expected canceled status, got %q", m.pruneModal.statusMsg)
	}
	m.Update(pruneResultMsg{seq: oldSeq, apply: true, res: daemon.pruneState().result})
	if m.pruneModal == nil {
		t.Fatal("stale prune result closed the canceled modal")
	}
}

func TestIssueEditorSubmitEscCancelsAndIgnoresStaleCreate(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	provider := &fakeCreatableProvider{
		name:        "tracker",
		displayName: "Tracker",
		available:   true,
		schema: issues.CreateSchema{
			SchemaVersion: issues.CreateSchemaVersion,
			Source:        "tracker",
			DisplayName:   "Tracker",
		},
		createFn: func(_ model.Project, req issues.CreateIssueRequest) (*model.IssueDetail, error) {
			return &model.IssueDetail{Issue: model.Issue{Source: "tracker", ID: "T-1", Title: req.Title}}, nil
		},
	}
	blocking := &blockingCreateProvider{fakeCreatableProvider: provider, started: started, release: release}
	m := newEditorTestModel(t, blocking)
	cmd := sendKey(m, "N")
	pumpCmd(m, cmd)
	m.issueEditor.titleInput.SetValue("Slow create")
	createCmd := sendKey(m, "ctrl+s")
	if !m.issueEditor.submitting {
		t.Fatal("expected submitting state")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- createCmd() }()
	<-started
	if view := viewText(m); !strings.Contains(view, "esc cancel") || strings.Contains(view, "ctrl+s create") {
		t.Fatalf("expected busy editor to show working status and wired cancel:\n%s", view)
	}
	sendKey(m, "esc")
	if m.issueEditor == nil || m.issueEditor.submitting {
		t.Fatal("expected Esc to cancel editor submit while keeping the modal")
	}
	msg := <-done
	m.Update(msg)
	if m.issueEditor == nil || !strings.Contains(m.issueEditor.errText, "Canceled creating issue") {
		t.Fatalf("stale create result changed editor: editor=%v err=%q", m.issueEditor != nil, m.issueEditor.errText)
	}
}

type blockingCreateProvider struct {
	*fakeCreatableProvider
	started chan struct{}
	release chan struct{}
}

func (p *blockingCreateProvider) Create(ctx context.Context, project model.Project, req issues.CreateIssueRequest) (*model.IssueDetail, error) {
	close(p.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestProjectScopeValidationEscCancels(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	provider := &blockingScopeProvider{scopeListingProvider: &scopeListingProvider{
		scopedIssueProvider: &scopedIssueProvider{fakeIssueProvider: &fakeIssueProvider{name: "linear", available: true}},
	}, started: started, release: release}
	m, _, _, _ := newTestHarnessModel(t)
	proj, _ := m.selectedProject()
	m.settingsModal = newSettingsModalWithConnectors(m.harnessReg, m.toolMgr, m.cfg, m.runner, m.issueReg, &proj, []issues.Provider{provider})
	m.settingsModal.tab = settingsTabProject
	if m.settingsModal.project == nil {
		t.Fatal("expected a project settings state")
	}
	m.settingsModal.project.providers = issues.ConfigurableOnly([]issues.Provider{provider})
	m.settingsModal.project.editing = true
	m.settingsModal.project.input.SetValue("OFF")
	_, _, _, cmd := m.settingsModal.submitProjectCustomScope()
	if cmd == nil || !m.settingsModal.project.validating {
		t.Fatal("expected validating state")
	}
	go func() { _ = cmd() }()
	<-started
	if view := viewText(m); !strings.Contains(view, "esc cancel") || strings.Contains(view, "↵ save") {
		t.Fatalf("expected validation view to replace save with wired cancel:\n%s", view)
	}
	sendKey(m, "esc")
	if m.settingsModal.project.validating || !m.settingsModal.project.editing {
		t.Fatalf("expected Esc to cancel validation and stay editing, validating=%v editing=%v", m.settingsModal.project.validating, m.settingsModal.project.editing)
	}
}

type blockingScopeProvider struct {
	*scopeListingProvider
	started chan struct{}
	release chan struct{}
}

func (p *blockingScopeProvider) ValidateScope(ctx context.Context, scope string) (string, error) {
	close(p.started)
	<-ctx.Done()
	return "", ctx.Err()
}

func TestRegisterHostBusyEscCancels(t *testing.T) {
	m, _, runner, _ := newTestHarnessModel(t)
	started := make(chan struct{}, 1)
	runner.runFn = func(ctx context.Context, _ string, name string, _ ...string) ([]byte, []byte, error) {
		if name == "rex" {
			select {
			case started <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return nil, nil, ctx.Err()
		}
		return nil, nil, errors.New("tailscale unavailable")
	}
	modal := newRegisterHostModal(m.hostsMgr)
	modal.step = hostStepProjectsRoot
	modal.aliasInput.SetValue("mini")
	modal.endpointInput.SetValue("ssh://mini")
	modal.rootInput.SetValue("")
	m.addHostModal = modal
	cmd := sendKey(m, "enter")
	if cmd == nil || !m.addHostModal.busy {
		t.Fatal("expected host registration to be busy")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	<-started
	if view := viewText(m); !strings.Contains(view, "esc cancel") || strings.Contains(view, "↵ add host") {
		t.Fatalf("expected host busy view to show wired cancel and no add button:\n%s", view)
	}
	sendKey(m, "esc")
	if m.addHostModal == nil || m.addHostModal.busy {
		t.Fatal("expected Esc to cancel host registration")
	}
	msg := <-done
	m.Update(msg)
	if m.addHostModal == nil {
		t.Fatal("stale cancelled host result closed modal")
	}
}

type deadlineRecordingDaemon struct {
	*fakeDaemon
	deadlines map[string]time.Duration
}

func (d *deadlineRecordingDaemon) record(ctx context.Context, name string) {
	if deadline, ok := ctx.Deadline(); ok {
		d.deadlines[name] = time.Until(deadline)
	}
}

func (d *deadlineRecordingDaemon) RunAction(ctx context.Context, params ipc.RunActionParams) (ipc.RunActionResult, error) {
	d.record(ctx, "run-action")
	return d.fakeDaemon.RunAction(ctx, params)
}

func (d *deadlineRecordingDaemon) Prune(ctx context.Context, params ipc.PruneParams) (ipc.PruneResult, error) {
	d.record(ctx, "prune")
	return d.fakeDaemon.Prune(ctx, params)
}

func (d *deadlineRecordingDaemon) ForwardRun(ctx context.Context, params ipc.ForwardRunParams) (ipc.ForwardRunResult, error) {
	d.record(ctx, "forward")
	return d.fakeDaemon.ForwardRun(ctx, params)
}

func TestInboxPruneAndProxyRequestsHaveBoundedTimeouts(t *testing.T) {
	m, fake, _, _ := newTestHarnessModel(t)
	d := &deadlineRecordingDaemon{fakeDaemon: fake, deadlines: map[string]time.Duration{}}
	m.daemon = d
	m.width, m.height = 120, 40
	m.activePane = paneMain
	m.mainTab = tabAgents
	run := permissionRun("run-a", "OFF-21", testPrompt, "h1", time.Minute)
	m.runs = []model.Run{run}
	if cmd := m.runActionCmd(run, model.RunAction{Kind: model.ActionApprove, PromptHash: "h1"}); cmd == nil {
		t.Fatal("expected run action cmd")
	} else {
		_ = cmd()
	}

	m.pruneModal = newPruneModal()
	if cmd := m.runPruneCmd(m.pruneModal.seq, m.pruneModal.params(false)); cmd == nil {
		t.Fatal("expected prune cmd")
	} else {
		_ = cmd()
	}
	m.pruneModal = nil

	selectAgentByID(t, m, run.ID)
	if cmd := m.proxySelectedRun(); cmd == nil {
		t.Fatal("expected proxy cmd")
	} else {
		_ = cmd()
	}
	for _, name := range []string{"run-action", "prune", "forward"} {
		got, ok := d.deadlines[name]
		if !ok || got <= 0 || got > requestTimeoutQuick+time.Second {
			t.Fatalf("%s timeout = %v (ok=%v), want bounded <= %v", name, got, ok, requestTimeoutQuick)
		}
	}
}

func TestRunActionsShowInlineProgressAndClearOnCompletion(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabAgents
	selectAgentByID(t, m, "run-1")

	cmd := sendKey(m, "s")
	if cmd == nil {
		t.Fatal("expected suspend cmd")
	}
	if !strings.Contains(viewText(m), "suspending...") {
		t.Fatalf("expected inline suspending status:\n%s", viewText(m))
	}
	pumpCmd(m, cmd)
	if m.runPendingLabel("run-1") != "" {
		t.Fatalf("expected pending cleared after suspend, got %q", m.runPendingLabel("run-1"))
	}

	cmd = sendKey(m, "x")
	if cmd == nil {
		t.Fatal("expected close cmd")
	}
	if !strings.Contains(viewText(m), "closing...") {
		t.Fatalf("expected inline closing status:\n%s", viewText(m))
	}
	pumpCmd(m, cmd)
	if m.runPendingLabel("run-1") != "" {
		t.Fatalf("expected pending cleared after close, got %q", m.runPendingLabel("run-1"))
	}

	cmd = sendKey(m, "p")
	if cmd == nil {
		t.Fatal("expected proxy cmd")
	}
	if !strings.Contains(viewText(m), "proxying...") {
		t.Fatalf("expected inline proxy status:\n%s", viewText(m))
	}
	pumpCmd(m, cmd)
	if m.runPendingLabel("run-1") != "" {
		t.Fatalf("expected pending cleared after proxy, got %q", m.runPendingLabel("run-1"))
	}
}

func TestReleaseShowsInlineProgress(t *testing.T) {
	m, daemon := releaseModel(t)
	sendKey(m, "x")
	if m.releaseConfirm == nil {
		t.Fatal("expected release confirm")
	}
	cmd := sendKey(m, "enter")
	if cmd == nil {
		t.Fatal("expected release cmd")
	}
	if !strings.Contains(viewText(m), "releasing...") {
		t.Fatalf("expected inline releasing status:\n%s", viewText(m))
	}
	if len(daemon.sessionState().releases.calls) != 0 {
		t.Fatal("expected release not sent before pumping cmd")
	}
	pumpCmd(m, cmd)
	if m.runPendingLabel(m.runs[0].ID) != "" {
		t.Fatal("expected pending cleared after release")
	}
}

func TestModalToastIsRenderedInsideOverlay(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatal("expected settings modal")
	}
	m.setToast("Modal-origin failure", true)
	view := viewText(m)
	if !strings.Contains(view, "Modal-origin failure") {
		t.Fatalf("expected toast inside modal overlay:\n%s", view)
	}
}

var (
	_ = config.DefaultConfig
	_ = hosts.Candidate{}
	_ = store.IssueDraftRecord{}
	_ = tools.ToolStatus{}
)
