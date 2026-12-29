package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestDispatchWizardDesignNativePlan(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabIssues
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
	sendKey(m, "enter")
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
	finalCmd := approveDispatch(t, m, "2")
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
	if got.Subagents != model.SubagentsNone || got.Context != "" {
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
	m.mainTab = tabIssues
	m.issueCursor = 1

	sendKey(m, "d")
	sendKey(m, "2")
	if m.wizard.currentStep() != stepContext {
		t.Fatalf("expected implement task to skip design hook and go to stepContext, got %v", m.wizard.currentStep())
	}
	sendKey(m, "enter")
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
	if m.wizard.currentStep() != stepTargetHost {
		t.Fatalf("expected selecting 2-5 sub-agents to advance to stepTargetHost, got %v", m.wizard.currentStep())
	}
	sendKey(m, "2")
	sendKey(m, "1")
	if m.wizard.currentStep() != stepReview {
		t.Fatalf("expected stepReview for implement task, got %v", m.wizard.currentStep())
	}
	sendKey(m, "1")
	finalCmd := approveDispatch(t, m, "1")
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
	if got.ReviewMethod != "adversarial" || got.MergePolicy != model.MergeYolo || got.DeliveryMethod != "adversarial" {
		t.Fatalf("expected adversarial review with YOLO merge, got %+v", got)
	}
}

func TestDispatchWizardDesignImplementLavishHumanReviewAndContext(t *testing.T) {
	m, daemon, runner, _ := newTestHarnessModel(t)
	runner.runFn = func(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
		if name == "agy" && len(args) == 1 && args[0] == "models" {
			return []byte("gemini-4-neon-xhigh\ngemini-4-neon-low\n"), nil, nil
		}
		return nil, nil, nil
	}
	m.activePane = paneMain
	m.mainTab = tabIssues
	m.issueCursor = 2

	sendKey(m, "d")
	sendKey(m, "3")
	if m.wizard.currentStep() != stepDesignHook {
		t.Fatalf("expected stepDesignHook for design+implement, got %v", m.wizard.currentStep())
	}
	sendKey(m, "1")
	for _, key := range []string{"q", "u", "i", "ctrl+j", "1", "enter"} {
		sendKey(m, key)
	}
	discCmd := sendKey(m, "2")
	pumpCmd(m, discCmd)
	sendKey(m, "2")
	sendKey(m, "3")
	if m.wizard.currentStep() != stepTargetHost {
		t.Fatalf("expected stepTargetHost after sub-agents, got %v", m.wizard.currentStep())
	}
	sendKey(m, "3")
	sendKey(m, "3")
	sendKey(m, "1")
	if m.wizard.currentStep() != stepMerge {
		t.Fatalf("expected stepMerge, got %v", m.wizard.currentStep())
	}
	finalCmd := approveDispatch(t, m, "2")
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
	if got.Harness != "agy" || got.Model != "gemini-4-neon-xhigh" || got.Effort != "" {
		t.Fatalf("unexpected harness/model/effort: %+v", got)
	}
	if got.Subagents != model.SubagentsMedium {
		t.Fatalf("expected subagents 5-10, got %q", got.Subagents)
	}
	if got.Context != "qui\n1" {
		t.Fatalf("expected multi-line context, got %q", got.Context)
	}
	if got.TargetHost != "mac-studio" || got.Priority != model.PriorityNormal {
		t.Fatalf("unexpected host/priority: %+v", got)
	}
	if got.ReviewMethod != "adversarial" || got.MergePolicy != model.MergeHuman || got.DeliveryMethod != "human-review" {
		t.Fatalf("expected adversarial review with a human merge, got %+v", got)
	}
	if !strings.Contains(m.toastCLI, "dispatch run start") || !strings.Contains(m.toastCLI, "--review adversarial --merge human") {
		t.Fatalf("expected equivalent CLI command in toastCLI, got %q", m.toastCLI)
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
	m.mainTab = tabIssues
	sendKey(m, "d")
	sendKey(m, "2")
	sendKey(m, "enter")
	if m.wizard.currentStep() != stepHarness {
		t.Fatalf("expected stepHarness, got %v", m.wizard.currentStep())
	}
	sendKey(m, "backspace")
	if m.wizard.currentStep() != stepContext {
		t.Fatalf("expected backspace to go back to stepContext, got %v", m.wizard.currentStep())
	}
	sendKey(m, "enter")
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
	m.mainTab = tabIssues
	m.issueCursor = 0
	sendKey(m, "d")
	if m.wizard == nil {
		t.Fatalf("expected horizontal chain launcher open on d")
	}

	sendKey(m, "2")
	sendKey(m, "enter")
	discCmd := sendKey(m, "1")
	pumpCmd(m, discCmd)

	if m.wizard.currentStep() != stepModel {
		t.Fatalf("expected stepModel, got %v", m.wizard.currentStep())
	}
	modelOpts := m.wizard.optionsForStep(stepModel)
	if len(modelOpts) != 2 || modelOpts[0].Label != "harness default" || modelOpts[0].Value != "" || modelOpts[1].Value != customModelOption {
		t.Fatalf("expected ONLY harness default and Custom model... when no models configured/discovered, got %+v", modelOpts)
	}

	chainView := viewText(m)
	for _, want := range []string{
		"dispatch · gh#42",
		"Implement TUI dashboard",
		"implement",
		"claude",
		"▾  model",
		"harness default",
		"Custom model...",
		"dispatch run start",
	} {
		if !strings.Contains(chainView, want) {
			t.Fatalf("expected %q in inline 3-pane vertical wizard view:\n%s", want, chainView)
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

	for i := 0; i < 5 && m.wizard.currentStep() != stepHarness; i++ {
		sendKey(m, "left")
	}
	if m.wizard.currentStep() != stepHarness {
		t.Fatalf("expected left to step back to stepHarness, got %v", m.wizard.currentStep())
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
	if agyOpts[0].Label != "harness default" || agyOpts[len(agyOpts)-1].Value != customModelOption {
		t.Fatalf("expected harness default first and Custom model... last, got %+v", agyOpts)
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
		t.Fatalf("expected picking 0 sub-agents to go to stepTargetHost, got %v", m.wizard.currentStep())
	}
	sendKey(m, "1")
	sendKey(m, "3")
	sendKey(m, "1")
	finalCmd := approveDispatch(t, m, "1")
	pumpCmd(m, finalCmd)

	if len(daemon.startedReqs) != 1 {
		t.Fatalf("expected 1 StartRun call, got %d", len(daemon.startedReqs))
	}
	got := daemon.startedReqs[0]
	if got.Task != model.TaskImplement || got.Harness != "agy" || got.Model != "" || got.Subagents != model.SubagentsNone || got.DeliveryMethod != "adversarial" {
		t.Fatalf("unexpected final DispatchRequest: %+v", got)
	}
}
