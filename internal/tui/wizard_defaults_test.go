package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestWizardSetDefaultAndFinishWithDefaults(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabIssues
	m.openDispatchWizardForIssue(m.issues[0])
	w := m.wizard
	if w == nil {
		t.Fatal("expected wizard open")
	}

	// Move to "Implement" (index 1 on stepTask) and save as default with s.
	sendKey(m, "j")
	sendKey(m, "s")
	if m.cfg.Defaults.Task != model.TaskImplement {
		t.Fatalf("expected saved task default implement, got %q", m.cfg.Defaults.Task)
	}
	reloaded, err := config.Load(m.cfg.BaseDir)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if reloaded.Defaults.Task != model.TaskImplement {
		t.Fatalf("expected persisted task default implement on disk, got %q", reloaded.Defaults.Task)
	}

	hint := w.stepHint(120)
	if !strings.Contains(hint, "set default s") || !strings.Contains(hint, "finish w/ defaults f") {
		t.Fatalf("expected default hints in wizard hint bar, got %q", hint)
	}
	view := viewText(m)
	if !strings.Contains(view, "Implement (default)") {
		t.Fatalf("expected (default) marker on saved default option:\n%s", view)
	}

	// Save additional defaults directly on config and verify finish w/ defaults uses all of them.
	if err := m.cfg.Update(func(c *config.Config) {
		c.Defaults.TargetHost = "mac-studio"
		c.Defaults.Priority = model.PriorityHigh
		c.Defaults.Subagents = model.SubagentsSmall
		c.Hooks.DefaultReview = model.ReviewSelf
		c.Hooks.DefaultMerge = model.MergeHuman
	}); err != nil {
		t.Fatalf("update config defaults: %v", err)
	}

	sendKey(m, "f")
	if w.currentStep() != stepConfirm {
		t.Fatalf("expected f to jump to confirm step, got %v", w.currentStep())
	}
	if w.req.Task != model.TaskImplement {
		t.Fatalf("expected Task=implement, got %q", w.req.Task)
	}
	if w.req.TargetHost != "mac-studio" {
		t.Fatalf("expected TargetHost=mac-studio, got %q", w.req.TargetHost)
	}
	if w.req.Priority != model.PriorityHigh {
		t.Fatalf("expected Priority=high, got %q", w.req.Priority)
	}
	if w.req.Subagents != model.SubagentsSmall {
		t.Fatalf("expected Subagents=small, got %q", w.req.Subagents)
	}
	if w.req.ReviewMethod != model.ReviewSelf || w.req.MergePolicy != model.MergeHuman {
		t.Fatalf("expected review=self merge=human, got review=%q merge=%q", w.req.ReviewMethod, w.req.MergePolicy)
	}
}

func TestWizardDefaultKeysFollowKeysToml(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	keysPath := filepath.Join(t.TempDir(), "keys.toml")
	content := "[keys.wizard]\ns = \"no_op\"\nf = \"no_op\"\nD = \"wizard_set_default\"\nF = \"wizard_finish_defaults\"\n"
	if err := os.WriteFile(keysPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	km, warnings := loadKeyMap(keysPath)
	if len(warnings) != 0 {
		t.Fatalf("unexpected keys.toml warnings: %v", warnings)
	}
	m.keys = km
	m.openDispatchWizardForIssue(m.issues[0])

	hint := m.wizard.stepHint(120)
	if !strings.Contains(hint, "set default ⇧D") || !strings.Contains(hint, "finish w/ defaults ⇧F") {
		t.Fatalf("expected rebound hints in wizard hint bar, got %q", hint)
	}
	if strings.Contains(hint, "set default s") || strings.Contains(hint, "finish w/ defaults f") {
		t.Fatalf("expected unbound defaults hidden from hint bar, got %q", hint)
	}

	sendKey(m, "f")
	if m.wizard.currentStep() == stepConfirm {
		t.Fatal("unbound f must not trigger finish w/ defaults")
	}
	sendKey(m, "D")
	if m.cfg.Defaults.Task != model.TaskDesign {
		t.Fatalf("expected rebound D to save task default, got %q", m.cfg.Defaults.Task)
	}
	sendKey(m, "F")
	if m.wizard.currentStep() != stepConfirm {
		t.Fatalf("expected rebound F to jump to confirm, got %v", m.wizard.currentStep())
	}
}

func TestWizardFinishDefaultsStopsWhenNoHarnessInstalled(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	if err := m.cfg.Update(func(c *config.Config) {
		c.Defaults.Harness = "disabled-harness"
	}); err != nil {
		t.Fatal(err)
	}
	m.openDispatchWizardForIssue(m.issues[0])
	m.wizard.harnesses = []harness.HarnessInfo{
		{Name: "disabled-harness", Enabled: false, Installed: true},
	}

	sendKey(m, "f")
	if m.wizard.currentStep() != stepHarness {
		t.Fatalf("expected f with no installed harness to stop at stepHarness, got %v", m.wizard.currentStep())
	}
	if m.wizard.req.Harness != "" {
		t.Fatalf("expected empty harness, got %q", m.wizard.req.Harness)
	}
	if m.wizard.defaultNotice == "" {
		t.Fatal("expected notice explaining why finish stopped at stepHarness")
	}
}

func TestWizardDefaultNoticeClearedOnBack(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.openDispatchWizardForIssue(m.issues[0])
	w := m.wizard

	sendKey(m, "f")
	if w.currentStep() != stepConfirm || w.defaultNotice == "" {
		t.Fatalf("expected confirm with notice after f, got step=%v notice=%q", w.currentStep(), w.defaultNotice)
	}
	sendKey(m, "esc")
	if w.currentStep() == stepConfirm {
		t.Fatal("expected esc to step back from confirm")
	}
	if w.defaultNotice != "" {
		t.Fatalf("expected notice cleared on back from confirm, got %q", w.defaultNotice)
	}

	sendKey(m, "s")
	if w.defaultNotice == "" {
		t.Fatal("expected notice after saving default")
	}
	sendKey(m, "h")
	if w.defaultNotice != "" {
		t.Fatalf("expected notice cleared on h back navigation, got %q", w.defaultNotice)
	}
}

func TestWizardCustomModelDefaultSaveAndMark(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.openDispatchWizardForIssue(m.issues[0])
	w := m.wizard
	w.modelOptions = []string{"discovered-model"}
	w.stepIdx = slices.Index(w.steps, stepModel)
	w.syncCursorForCurrentStep()

	// Move cursor to Custom model... with empty input: must refuse.
	w.cursor = len(w.optionsForStep(stepModel)) - 1
	sendKey(m, "s")
	if m.cfg.Defaults.Model != "" {
		t.Fatalf("expected blank custom model not to be saved, got %q", m.cfg.Defaults.Model)
	}
	if !strings.Contains(w.defaultNotice, "Enter a custom model id") {
		t.Fatalf("expected blank custom model refusal notice, got %q", w.defaultNotice)
	}

	// With a custom model id present, s saves the trimmed value and marks Custom model... as (default).
	w.customModelInput.SetValue("  my-custom-model  ")
	sendKey(m, "s")
	if m.cfg.Defaults.Model != "my-custom-model" {
		t.Fatalf("expected saved custom model default, got %q", m.cfg.Defaults.Model)
	}
	if !w.isSavedDefault(stepModel, customModelOption) {
		t.Fatal("expected Custom model... to be marked as saved default when model is not in discovered list")
	}
	if w.isSavedDefault(stepModel, "discovered-model") {
		t.Fatal("did not expect discovered-model to be marked as saved default")
	}
	view := viewText(m)
	if !strings.Contains(view, "Custom model... (default)") {
		t.Fatalf("expected rendered (default) marker on Custom model...:\n%s", view)
	}

	// When a discovered model is saved as default, Custom model... must not be marked.
	if err := m.cfg.Update(func(c *config.Config) {
		c.Defaults.Model = "discovered-model"
	}); err != nil {
		t.Fatal(err)
	}
	if !w.isSavedDefault(stepModel, "discovered-model") {
		t.Fatal("expected discovered-model to be marked as saved default")
	}
	if w.isSavedDefault(stepModel, customModelOption) {
		t.Fatal("did not expect Custom model... to be marked when saved model is in discovered list")
	}
}

func TestWizardFinishDefaultsRefreshesModelOptionsForEffortSync(t *testing.T) {
	info := agyInfo()
	info.Models = []string{"gemini-pro-orchestrator"}
	w := newOptionsWizard(t, info)
	w.modelOptions = []string{"stale-other-harness-model"}
	w.req.Harness = ""
	if err := w.cfg.Update(func(c *config.Config) {
		c.Defaults.Task = model.TaskImplement
		c.Defaults.Harness = "agy"
		c.Defaults.Model = "gemini-pro-orchestrator"
		c.Defaults.Effort = "high"
	}); err != nil {
		t.Fatal(err)
	}

	w.update(keyPress("f"))
	if w.currentStep() != stepConfirm {
		t.Fatalf("expected f to jump to confirm, got %v", w.currentStep())
	}
	if !slices.Equal(w.modelOptions, []string{"gemini-pro-orchestrator"}) {
		t.Fatalf("expected modelOptions loaded for agy, got %v", w.modelOptions)
	}
	if slices.Contains(w.steps, stepEffort) || w.req.Effort != "" {
		t.Fatalf("expected stepEffort removed and effort cleared for agy model without effort support, got steps=%v effort=%q", w.steps, w.req.Effort)
	}
}
