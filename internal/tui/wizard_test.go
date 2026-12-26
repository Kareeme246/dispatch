package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
)

func newOptionsWizard(t *testing.T, harnesses ...harness.HarnessInfo) *dispatchWizard {
	t.Helper()
	issue := model.Issue{Source: "linear", ID: "OFF-17", Title: "Clean up dispatch text"}
	return newDispatchWizard(config.DefaultConfig(t.TempDir()), model.Project{Name: "alpha"}, issue, harnesses, nil, nil)
}

func agyInfo() harness.HarnessInfo {
	return harness.HarnessInfo{
		Name: "agy", Adapter: "agy", Installed: true, Enabled: true,
		Efforts: []string{"none", "low", "medium", "high", "xhigh", "max"},
		Models:  []string{"gemini-4-neon-high", "gemini-4-neon-low", "gemini-pro-orchestrator"},
	}
}

func pickOption(t *testing.T, w *dispatchWizard, value string) {
	t.Helper()
	if w.currentStep() == stepContext {
		w.update(keyPress("enter"))
	}
	for i, opt := range w.optionsForStep(w.currentStep()) {
		if opt.Value == value {
			w.cursor = i
			w.selectOption(opt)
			return
		}
	}
	t.Fatalf("no option %q in step %q", value, w.stepTitle(w.currentStep()))
}

func TestWizardOptionsShowOnlyLabelsExceptPriorityAndMerge(t *testing.T) {
	w := newOptionsWizard(t, agyInfo())
	w.hosts = []model.HostMetrics{{Alias: "local", Reason: "idle"}}
	for step := stepTask; step <= stepMerge; step++ {
		for _, opt := range w.optionsForStep(step) {
			if hasDesc := opt.Description != ""; hasDesc != (step == stepPriority || step == stepMerge) {
				t.Errorf("step %q option %q has description %q", w.stepTitle(step), opt.Label, opt.Description)
			}
		}
	}

	labels := make([]string, 0, 3)
	for _, opt := range w.optionsForStep(stepTask) {
		labels = append(labels, opt.Label)
	}
	if want := []string{"Plan", "Implement", "Plan + Implement"}; !slices.Equal(labels, want) {
		t.Fatalf("task labels = %v, want %v", labels, want)
	}
}

func TestWizardListsOnlyInstalledEnabledHarnesses(t *testing.T) {
	w := newOptionsWizard(t,
		harness.HarnessInfo{Name: "claude", Adapter: "claude", Installed: true, Enabled: true},
		harness.HarnessInfo{Name: "claude-work", Adapter: "claude", Installed: true, Enabled: true},
		harness.HarnessInfo{Name: "codex", Adapter: "codex", Installed: true},
		harness.HarnessInfo{Name: "opencode", Adapter: "opencode", Enabled: true},
	)
	got := w.optionsForStep(stepHarness)
	want := []wizardOption{{Value: "claude", Label: "claude"}, {Value: "claude-work", Label: "claude-work"}}
	if !slices.Equal(got, want) {
		t.Fatalf("harness options = %+v, want %+v", got, want)
	}
}

func TestWizardWithoutInstalledHarnessExplainsAndBlocks(t *testing.T) {
	w := newOptionsWizard(t, harness.HarnessInfo{Name: "claude", Adapter: "claude", Enabled: true})
	pickOption(t, w, string(model.TaskImplement))
	w.update(keyPress("enter"))
	view := strings.Join(w.renderVerticalAccordion(defaultStyles(), 80, 24, ""), "\n")
	if !strings.Contains(view, "no installed harness") {
		t.Fatalf("expected empty harness message:\n%s", view)
	}
	if done, _, _, _ := w.update(keyPress("enter")); done || w.currentStep() != stepHarness {
		t.Fatalf("expected enter to stay on the harness step, got %q", w.stepTitle(w.currentStep()))
	}
}

func TestWizardCompletedRowsUseLabels(t *testing.T) {
	w := newOptionsWizard(t, agyInfo())
	pickOption(t, w, string(model.TaskDesign))
	pickOption(t, w, "native-plan")
	if got := w.chosenValue(stepTask); got != "Plan" {
		t.Errorf("task row = %q", got)
	}
	if got := w.chosenValue(stepDesignHook); got != "Native Plan (Harness Planning Mode)" {
		t.Errorf("plan row = %q", got)
	}
	if got := w.chosenValue(stepContext); got != "none" {
		t.Errorf("context row = %q", got)
	}
	if got := w.chosenValue(stepSubagents); got != "0 (none)" {
		t.Errorf("sub-agents row = %q", got)
	}
	if got := w.chosenValue(stepPriority); got != "P2 Normal" {
		t.Errorf("priority row = %q", got)
	}
	if got := w.chosenValue(stepModel); got != "harness default" {
		t.Errorf("model row = %q", got)
	}
}

func TestWizardEffortStepFollowsAgyModel(t *testing.T) {
	w := newOptionsWizard(t, agyInfo())
	pickOption(t, w, string(model.TaskImplement))
	pickOption(t, w, "agy")
	pickOption(t, w, "")
	if w.currentStep() != stepEffort {
		t.Fatalf("harness default should offer effort, got %q", w.stepTitle(w.currentStep()))
	}
	pickOption(t, w, "low")

	for _, name := range []string{"gemini-4-neon-high", "gemini-pro-orchestrator"} {
		w.stepIdx = slices.Index(w.steps, stepModel)
		pickOption(t, w, name)
		if w.currentStep() != stepSubagents || w.req.Effort != "" {
			t.Fatalf("%s: step %q effort %q, want sub-agents and no effort", name, w.stepTitle(w.currentStep()), w.req.Effort)
		}
		if cli := formatDispatchCLI(w.previewRequest()); strings.Contains(cli, "--effort") {
			t.Fatalf("%s: unexpected effort in %q", name, cli)
		}
	}

	w.stepIdx = slices.Index(w.steps, stepModel)
	w.editingCustomModel = true
	w.customModelInput.SetValue("gemini-5-new-medium")
	w.update(keyPress("enter"))
	if w.currentStep() != stepSubagents {
		t.Fatalf("custom suffixed model should skip effort, got %q", w.stepTitle(w.currentStep()))
	}

	w.stepIdx = slices.Index(w.steps, stepModel)
	pickOption(t, w, "")
	if w.currentStep() != stepEffort {
		t.Fatalf("effort step should return for harness default, got %q", w.stepTitle(w.currentStep()))
	}
}
