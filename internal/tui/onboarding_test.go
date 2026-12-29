package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func TestOnboardingWalkthroughConfiguresSandboxProfileAndServers(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.DefaultConfig(tmpDir)
	cfg.Hosts = []config.HostConfig{{Alias: "pro16", Transport: "rex", RexHost: "pro16", Server: true}}
	if err := cfg.Save(); err != nil {
		t.Fatalf("cfg.Save: %v", err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	runner := &fakeRunner{
		paths: map[string]string{
			"rex":        "/usr/local/bin/rex",
			"lavish-axi": "/usr/local/bin/lavish-axi",
			"claude":     "/usr/local/bin/claude",
		},
	}
	m := newModelWithDeps(cfg, st, runner, &fakeDaemon{}, nil)
	m.width = 120
	m.height = 40

	var copied []string
	m.copyText = func(text string) tea.Cmd {
		copied = append(copied, text)
		return func() tea.Msg { return copiedMsg{} }
	}
	m.onboardingModal.copyText = m.copyText

	if m.onboardingModal == nil || m.onboardingModal.step != onboardStepTools {
		t.Fatalf("expected onboarding at tools step, got %+v", m.onboardingModal)
	}
	if view := viewText(m); !strings.Contains(view, "lavish-axi") || !strings.Contains(view, "sandboxes") || !strings.Contains(view, "servers") {
		t.Fatalf("expected 5-step tabs and lavish-axi note in onboarding step 1:\n%s", view)
	}

	sendKey(m, "enter")
	if m.onboardingModal.step != onboardStepHarnesses {
		t.Fatalf("expected harnesses step, got %v", m.onboardingModal.step)
	}
	sendKey(m, "n")
	if !m.onboardingModal.addingHarness {
		t.Fatal("expected inline add-harness form inside onboarding")
	}
	for _, ch := range "claude-team" {
		sendKey(m, string(ch))
	}
	sendKey(m, "enter")
	sendKey(m, "enter")
	for _, ch := range "CLAUDE_CONFIG_DIR=~/.claude-team" {
		sendKey(m, string(ch))
	}
	sendKey(m, "enter")
	if m.onboardingModal.addingHarness {
		t.Fatalf("expected add-harness form closed after save, err=%q", m.onboardingModal.errText)
	}
	reloaded, err := config.Load(tmpDir)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if hc, ok := reloaded.Harnesses["claude-team"]; !ok || hc.Env["CLAUDE_CONFIG_DIR"] != "~/.claude-team" {
		t.Fatalf("expected claude-team saved in config, got ok=%v hc=%+v", ok, hc)
	}

	sendKey(m, "e")
	if m.onboardingModal.step != onboardStepSandboxes {
		t.Fatalf("expected sandboxes step, got %v", m.onboardingModal.step)
	}
	sbView := viewText(m)
	for _, want := range []string{"sandbox setup", "provider", "memory limit", "cpu cores", "tart max macos vms", "tart base macos image", "extra allowed hosts"} {
		if !strings.Contains(sbView, want) {
			t.Fatalf("expected %q in sandbox onboarding view:\n%s", want, sbView)
		}
	}

	pickChoice(t, m, &m.onboardingModal.sandboxForm.providerIdx, 2)
	if m.onboardingModal.sandboxForm.selectedProvider() != model.SandboxOpenShell {
		t.Fatalf("expected openshell selected, got %v", m.onboardingModal.sandboxForm.selectedProvider())
	}
	sendKey(m, "tab")
	for _, ch := range "12g" {
		sendKey(m, string(ch))
	}
	sendKey(m, "tab")
	for _, ch := range "6" {
		sendKey(m, string(ch))
	}
	sendKey(m, "tab")
	pickChoice(t, m, &m.onboardingModal.sandboxForm.maxVMsIdx, 2)
	sendKey(m, "tab")
	for _, ch := range "ghcr.io/example/macos:v1" {
		sendKey(m, string(ch))
	}
	sendKey(m, "tab")
	for _, ch := range "api.github.com, registry.npmjs.org" {
		sendKey(m, string(ch))
	}

	saveCmd := sendKey(m, "ctrl+s")
	if saveCmd == nil {
		t.Fatalf("expected async sandbox readiness check on save, err=%q", m.onboardingModal.errText)
	}
	pumpCmd(m, saveCmd)

	savedSB, err := config.ReadSandbox(tmpDir)
	if err != nil {
		t.Fatalf("ReadSandbox: %v", err)
	}
	if savedSB.Provider != model.SandboxOpenShell || savedSB.Memory != "12g" || savedSB.CPUs != 6 || savedSB.MaxVMs != 2 || savedSB.TartBaseImage != "ghcr.io/example/macos:v1" || !slices.Equal(savedSB.AllowHosts, []string{"api.github.com", "registry.npmjs.org"}) {
		t.Fatalf("unexpected saved sandbox config: %+v", savedSB)
	}

	m.onboardingModal.sandboxForm.field = sandboxFieldProvider
	m.onboardingModal.sandboxForm.focusField()
	pickChoice(t, m, &m.onboardingModal.sandboxForm.providerIdx, 3)
	if m.onboardingModal.sandboxForm.selectedProvider() != model.SandboxTart {
		t.Fatalf("expected tart selected, got %v", m.onboardingModal.sandboxForm.selectedProvider())
	}
	tartCmd := sendKey(m, "ctrl+s")
	pumpCmd(m, tartCmd)
	stillSB, err := config.ReadSandbox(tmpDir)
	if err != nil || stillSB.Provider != model.SandboxOpenShell {
		t.Fatalf("expected unready tart refused without overwriting openshell, got %+v err=%v", stillSB, err)
	}
	if !strings.Contains(m.onboardingModal.errText, "dispatch sandbox setup tart") {
		t.Fatalf("expected setup command in error text, got %q", m.onboardingModal.errText)
	}
	pumpCmd(m, sendKey(m, "ctrl+y"))
	if len(copied) == 0 || copied[len(copied)-1] != "dispatch sandbox setup tart" {
		t.Fatalf("expected copied tart setup command, got %v", copied)
	}

	sendKey(m, "ctrl+n")
	if m.onboardingModal.step != onboardStepServers {
		t.Fatalf("expected servers step, got %v", m.onboardingModal.step)
	}
	srvView := viewText(m)
	for _, want := range []string{"remote rex servers", "pro16", "+ add remote rex server", "continue to projects"} {
		if !strings.Contains(srvView, want) {
			t.Fatalf("expected %q in servers onboarding step:\n%s", want, srvView)
		}
	}
	pumpCmd(m, sendKey(m, "y"))
	if copied[len(copied)-1] != "dispatch server update pro16" {
		t.Fatalf("expected copied server update command, got %v", copied)
	}

	sendKey(m, "j")
	addHostCmd := sendKey(m, "enter")
	if m.addHostModal == nil || m.onboardingModal != nil {
		t.Fatalf("expected addHostModal opened from servers onboarding step, addHost=%v ob=%v", m.addHostModal, m.onboardingModal)
	}
	pumpCmd(m, addHostCmd)
	sendKey(m, "esc")
	if m.addHostModal != nil || m.onboardingModal == nil || m.onboardingModal.step != onboardStepServers {
		t.Fatalf("expected cancelling addHostModal to return to servers step, addHost=%v ob=%v", m.addHostModal, m.onboardingModal)
	}

	m.onboardingModal.serverCursor = 2
	sendKey(m, "enter")
	if m.onboardingModal.step != onboardStepProject {
		t.Fatalf("expected continue to projects to reach project step, got %v", m.onboardingModal.step)
	}
	sendKey(m, "s")
	if m.onboardingModal != nil {
		t.Fatal("expected onboarding closed after skip")
	}
	doneCfg, err := config.Load(tmpDir)
	if err != nil || !doneCfg.OnboardingCompleted {
		t.Fatalf("expected OnboardingCompleted=true persisted, got %+v err=%v", doneCfg, err)
	}
}

func TestSettingsReplayOnboardingButtonAndPreservedConfig(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 40
	if err := m.cfg.Update(func(c *config.Config) {
		c.OnboardingCompleted = true
		c.Sandbox = config.SandboxConfig{
			Provider:      model.SandboxOpenShell,
			Memory:        "16g",
			CPUs:          8,
			MaxVMs:        2,
			TartBaseImage: "ghcr.io/example/custom:1",
			AllowHosts:    []string{"api.github.com"},
		}
	}); err != nil {
		t.Fatalf("cfg.Update: %v", err)
	}

	sendKey(m, ",")
	m.settingsModal.tab = settingsTabWorkflow
	m.settingsModal.workflow.cursor = workflowRowReplayOnboarding
	wfView := viewText(m)
	if !strings.Contains(wfView, "replay onboarding") || !strings.Contains(wfView, "↵ replay onboarding") {
		t.Fatalf("expected visible replay onboarding row and button in workflow settings:\n%s", wfView)
	}

	sendKey(m, "enter")
	if m.settingsModal != nil || m.onboardingModal == nil {
		t.Fatalf("expected replay onboarding button to close settings and launch onboarding, settings=%v ob=%v", m.settingsModal, m.onboardingModal)
	}
	sendKey(m, "e")
	sendKey(m, "e")
	if m.onboardingModal.step != onboardStepSandboxes {
		t.Fatalf("expected sandboxes step, got %v", m.onboardingModal.step)
	}
	f := m.onboardingModal.sandboxForm
	if f.selectedProvider() != model.SandboxOpenShell || f.memoryInput.Value() != "16g" || f.cpusInput.Value() != "8" || f.maxVMsIdx != 2 || f.tartBaseInput.Value() != "ghcr.io/example/custom:1" || f.allowInput.Value() != "api.github.com" {
		t.Fatalf("expected replayed onboarding sandbox form pre-filled from config, got provider=%v mem=%q cpus=%q maxVMsIdx=%d base=%q allow=%q", f.selectedProvider(), f.memoryInput.Value(), f.cpusInput.Value(), f.maxVMsIdx, f.tartBaseInput.Value(), f.allowInput.Value())
	}
	sendKey(m, "esc")
	if m.onboardingModal != nil {
		t.Fatal("expected esc to close replayed onboarding")
	}

	sendKey(m, ",")
	m.settingsModal.tab = settingsTabTools
	m.settingsModal.toolCursor = len(m.settingsModal.tools) + 1
	toolsView := viewText(m)
	if !strings.Contains(toolsView, "replay onboarding") || !strings.Contains(toolsView, "↵ replay onboarding") {
		t.Fatalf("expected visible replay onboarding button on Tools settings tab:\n%s", toolsView)
	}
	sendKey(m, "enter")
	if m.settingsModal != nil || m.onboardingModal == nil {
		t.Fatalf("expected Enter on Tools replay onboarding button to launch onboarding, settings=%v ob=%v", m.settingsModal, m.onboardingModal)
	}
}

func TestSettingsSandboxFormServersSubViewAndProjectSandboxOverride(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 40
	if err := m.cfg.Update(func(c *config.Config) {
		c.Hosts = []config.HostConfig{{Alias: "pro16", Transport: "rex", RexHost: "pro16", Server: true}}
	}); err != nil {
		t.Fatalf("cfg.Update: %v", err)
	}

	var copied []string
	m.copyText = func(text string) tea.Cmd {
		copied = append(copied, text)
		return func() tea.Msg { return copiedMsg{} }
	}

	m.activePane = paneProjects
	m.projectCursor = 1
	pumpCmd(m, sendKey(m, ","))
	if m.settingsModal == nil || m.settingsModal.tab != settingsTabProject {
		t.Fatalf("expected settings on project tab, got %+v", m.settingsModal)
	}
	m.settingsModal.project.providerCursor = m.settingsModal.project.sandboxRowIndex()
	projView := viewText(m)
	if !strings.Contains(projView, "sandbox override") || !strings.Contains(projView, "inherit (global: none)") {
		t.Fatalf("expected sandbox override row on project settings tab:\n%s", projView)
	}
	sendKey(m, "enter")
	if !m.settingsModal.project.pickingSandbox {
		t.Fatal("expected Enter on project sandbox row to open sandbox picker")
	}
	m.settingsModal.project.sandboxCursor = 3
	pumpCmd(m, sendKey(m, "enter"))
	savedProj, err := m.store.GetProject("alpha")
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	if savedProj.SandboxProvider != model.SandboxTart {
		t.Fatalf("expected project sandbox override tart persisted, got %q", savedProj.SandboxProvider)
	}

	m.settingsModal.tab = settingsTabWorkflow
	m.settingsModal.workflow.cursor = workflowRowSandboxForm
	sendKey(m, "enter")
	if !m.settingsModal.workflow.sandboxFormOpen {
		t.Fatal("expected Enter on sandbox form row to open sandbox form sub-view")
	}
	pickChoice(t, m, &m.settingsModal.workflow.sandboxForm.providerIdx, 2)
	sendKey(m, "tab")
	for _, ch := range "bogus" {
		sendKey(m, string(ch))
	}
	sendKey(m, "ctrl+s")
	if !strings.Contains(m.settingsModal.errText, "sandbox.memory") {
		t.Fatalf("expected validation error for bogus memory, got %q", m.settingsModal.errText)
	}
	m.settingsModal.workflow.sandboxForm.memoryInput.SetValue("10g")
	m.settingsModal.workflow.sandboxForm.cpusInput.SetValue("6")
	m.settingsModal.workflow.sandboxForm.maxVMsIdx = 1
	pumpCmd(m, sendKey(m, "ctrl+s"))
	if m.settingsModal.workflow.sandboxFormOpen {
		t.Fatalf("expected sandbox form closed after valid save, err=%q", m.settingsModal.errText)
	}
	savedSB, err := config.ReadSandbox(m.cfg.BaseDir)
	if err != nil {
		t.Fatalf("ReadSandbox: %v", err)
	}
	if savedSB.Provider != model.SandboxOpenShell || savedSB.Memory != "10g" || savedSB.CPUs != 6 || savedSB.MaxVMs != 1 {
		t.Fatalf("unexpected saved sandbox config from settings form: %+v", savedSB)
	}

	m.settingsModal.workflow.cursor = workflowRowServers
	sendKey(m, "enter")
	if !m.settingsModal.workflow.serversOpen {
		t.Fatal("expected Enter on remote servers row to open servers sub-view")
	}
	srvView := viewText(m)
	if !strings.Contains(srvView, "pro16") || !strings.Contains(srvView, "+ add remote rex server") {
		t.Fatalf("expected pro16 and add server choice in servers sub-view:\n%s", srvView)
	}
	pumpCmd(m, sendKey(m, "y"))
	if len(copied) == 0 || copied[len(copied)-1] != "dispatch server update pro16" {
		t.Fatalf("expected copied server update command from settings, got %v", copied)
	}
	sendKey(m, "j")
	addCmd := sendKey(m, "enter")
	if m.settingsModal != nil || m.addHostModal == nil {
		t.Fatalf("expected + add remote rex server in settings to open addHostModal, settings=%v host=%v", m.settingsModal, m.addHostModal)
	}
	pumpCmd(m, addCmd)
	sendKey(m, "esc")

	m.openProjectInfo(savedProj)
	infoView := viewText(m)
	if !strings.Contains(infoView, "Sandbox") || !strings.Contains(infoView, "tart") {
		t.Fatalf("expected project info pane to show Sandbox tart:\n%s", infoView)
	}
}

func TestSandboxFormStatusAndSetupVisibleOnStandardTerminal(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 80
	m.height = 24

	m.onboardingModal = m.newOnboarding()
	m.onboardingModal.step = onboardStepSandboxes
	pickChoice(t, m, &m.onboardingModal.sandboxForm.providerIdx, 3)
	pumpCmd(m, sendKey(m, "ctrl+r"))
	obFailView := viewText(m)
	if !strings.Contains(obFailView, "sbx is not installed") || !strings.Contains(obFailView, "dispatch sandbox setup tart") {
		t.Fatalf("expected readiness problem and setup command visible at 80x24 in onboarding field 0:\n%s", obFailView)
	}

	for range sandboxFieldAllowHosts {
		sendKey(m, "tab")
	}
	if m.onboardingModal.sandboxForm.field != sandboxFieldAllowHosts {
		t.Fatalf("expected focus on sandboxFieldAllowHosts, got %d", m.onboardingModal.sandboxForm.field)
	}
	pumpCmd(m, sendKey(m, "enter"))
	obLowerFailView := viewText(m)
	if !strings.Contains(obLowerFailView, "sbx is not installed") || !strings.Contains(obLowerFailView, "dispatch sandbox setup tart") {
		t.Fatalf("expected readiness problem and setup command visible at 80x24 when submitting from allow_hosts in onboarding:\n%s", obLowerFailView)
	}

	sendKey(m, "tab")
	pickChoice(t, m, &m.onboardingModal.sandboxForm.providerIdx, 2)
	for range sandboxFieldAllowHosts {
		sendKey(m, "tab")
	}
	pumpCmd(m, sendKey(m, "ctrl+r"))
	obReadyView := viewText(m)
	if !strings.Contains(obReadyView, "openshell is ready") || !strings.Contains(obReadyView, "dispatch sandbox setup openshell") {
		t.Fatalf("expected ready note and setup command visible at 80x24 when checking from allow_hosts in onboarding:\n%s", obReadyView)
	}

	sendKey(m, "esc")
	sendKey(m, ",")
	m.settingsModal.tab = settingsTabWorkflow
	sendKey(m, "f")
	if !m.settingsModal.workflow.sandboxFormOpen {
		t.Fatal("expected f from workflow cursor 0 to open sandbox form")
	}
	pickChoice(t, m, &m.settingsModal.workflow.sandboxForm.providerIdx, 3)
	for range sandboxFieldAllowHosts {
		sendKey(m, "tab")
	}
	if m.settingsModal.workflow.sandboxForm.field != sandboxFieldAllowHosts {
		t.Fatalf("expected settings sandbox form on sandboxFieldAllowHosts, got %d", m.settingsModal.workflow.sandboxForm.field)
	}
	pumpCmd(m, sendKey(m, "enter"))
	settingsFailView := viewText(m)
	if !strings.Contains(settingsFailView, "sbx is not installed") || !strings.Contains(settingsFailView, "dispatch sandbox setup tart") {
		t.Fatalf("expected readiness problem and setup command visible at 80x24 when submitting from allow_hosts in settings:\n%s", settingsFailView)
	}
}

func TestOnboardingSandboxAndServersClearStaleErrText(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 100
	m.height = 36

	m.onboardingModal = m.newOnboarding()
	m.onboardingModal.step = onboardStepSandboxes
	m.onboardingModal.sandboxForm.memoryInput.SetValue("bogus")
	sendKey(m, "ctrl+s")
	if m.onboardingModal.errText == "" {
		t.Fatal("expected validation error for bogus memory")
	}
	m.onboardingModal.sandboxForm.memoryInput.SetValue("8g")
	pickChoice(t, m, &m.onboardingModal.sandboxForm.providerIdx, 0)
	sendKey(m, "ctrl+s")
	if m.onboardingModal.errText != "" {
		t.Fatalf("expected stale errText cleared on keypress in sandbox step, got %q", m.onboardingModal.errText)
	}
	if !strings.Contains(m.onboardingModal.statusMsg, "Saved sandbox settings") {
		t.Fatalf("expected saved statusMsg after fixing memory, got %q", m.onboardingModal.statusMsg)
	}

	sendKey(m, "ctrl+n")
	if m.onboardingModal.step != onboardStepServers {
		t.Fatalf("expected servers step, got %v", m.onboardingModal.step)
	}
	m.onboardingModal.errText = "stale server error"
	sendKey(m, "j")
	if m.onboardingModal.errText != "" {
		t.Fatalf("expected stale errText cleared on keypress in servers step, got %q", m.onboardingModal.errText)
	}
}

func TestWorkflowFShortcutServerRowAndBusyPasteGuard(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 120
	m.height = 40
	if err := m.cfg.Update(func(c *config.Config) {
		c.Role = config.RoleServer
		c.Sandbox.MaxVMs = 0
	}); err != nil {
		t.Fatalf("cfg.Update: %v", err)
	}

	sendKey(m, ",")
	m.settingsModal.tab = settingsTabWorkflow
	m.settingsModal.workflow.cursor = 0
	wfView := viewText(m)
	if !strings.Contains(wfView, "tart max 2 vm") {
		t.Fatalf("expected server role auto max_vms to display tart max 2 vm:\n%s", wfView)
	}

	sendKey(m, "f")
	if !m.settingsModal.workflow.sandboxFormOpen {
		t.Fatal("expected f on workflow row 0 to open sandbox form")
	}

	pickChoice(t, m, &m.settingsModal.workflow.sandboxForm.providerIdx, 3)
	sendKey(m, "tab")
	checkCmd := sendKey(m, "ctrl+r")
	if checkCmd == nil || !m.settingsModal.busy {
		t.Fatalf("expected async sandbox check busy, cmd=%v busy=%v", checkCmd, m.settingsModal.busy)
	}
	m.Update(tea.PasteMsg{Content: "99g"})
	if got := m.settingsModal.workflow.sandboxForm.memoryInput.Value(); got != "" {
		t.Fatalf("expected paste ignored while sandbox check is busy, got %q", got)
	}
	pumpCmd(m, checkCmd)
	if m.settingsModal.busy {
		t.Fatal("expected sandbox check finished")
	}
}

func pickChoice(t *testing.T, m *Model, current *int, want int) {
	t.Helper()
	sendKey(m, "l")
	for range 6 {
		if *current == want {
			return
		}
		sendKey(m, "l")
	}
	t.Fatalf("h/l never reached choice %d", want)
}
