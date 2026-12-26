package tui

import (
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func wizardAt(t *testing.T, target wizardStep, picks map[wizardStep]string) *dispatchWizard {
	t.Helper()
	w := newOptionsWizard(t, agyInfo())
	for w.currentStep() != target {
		step := w.currentStep()
		if step == stepContext {
			w.update(keyPress("enter"))
			continue
		}
		value, ok := picks[step]
		if !ok {
			value = w.optionsForStep(step)[0].Value
		}
		pickOption(t, w, value)
	}
	return w
}

func TestWizardReviewAndMergeStepsAndPreview(t *testing.T) {
	implement := map[wizardStep]string{stepTask: string(model.TaskImplement)}
	w := wizardAt(t, stepReview, implement)
	if got := w.optionsForStep(stepReview); len(got) != 2 || got[0].Label != "Adversarial Review (no-mistakes)" || got[1].Label != "Self-review" {
		t.Fatalf("review options = %+v", got)
	}
	pickOption(t, w, model.ReviewSelf)
	if w.stepTitle(w.currentStep()) != "merge" || w.chosenValue(stepReview) != "Self-review" {
		t.Fatalf("step = %q, review row = %q", w.stepTitle(w.currentStep()), w.chosenValue(stepReview))
	}
	w.cursor = 1
	if cli := formatDispatchCLI(w.previewRequest()); !strings.HasSuffix(cli, "--review self --merge human") {
		t.Fatalf("preview = %s", cli)
	}
	w.selectOption(w.optionsForStep(stepMerge)[1])
	done, _, req, _ := w.update(keyPress("y"))
	if !done || req.ReviewMethod != model.ReviewSelf || req.MergePolicy != model.MergeHuman || req.DeliveryMethod != "human-review" {
		t.Fatalf("done=%v req=%+v", done, req)
	}
}

func TestWizardStartsOnTheConfiguredDelivery(t *testing.T) {
	w := wizardAt(t, stepPriority, map[wizardStep]string{stepTask: string(model.TaskImplement)})
	w.cfg.Hooks.DefaultReview, w.cfg.Hooks.DefaultMerge = "ship-it", model.MergeHuman
	w.cfg.Hooks.Review = append(w.cfg.Hooks.Review, config.HookConfig{Name: "ship-it"})
	pickOption(t, w, string(model.PriorityNormal))
	if w.cursor != 2 {
		t.Fatalf("review cursor = %d", w.cursor)
	}
	pickOption(t, w, "ship-it")
	if w.cursor != 1 {
		t.Fatalf("merge cursor = %d", w.cursor)
	}
}

func TestSettingsCycleDeliveryDefaults(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	m := &harnessSettingsModal{tab: settingsTabWorkflow, workflow: &workflowSettingsState{cfg: cfg, cursor: workflowRowReview}}
	m.updateWorkflowTab(keyPress("enter"))
	m.workflow.cursor = workflowRowMerge
	m.updateWorkflowTab(keyPress("enter"))
	saved, err := config.Load(cfg.BaseDir)
	if err != nil || saved.DefaultDelivery() != (model.Delivery{Review: model.ReviewSelf, Merge: model.MergeHuman}) {
		t.Fatalf("saved %+v err=%v", saved.DefaultDelivery(), err)
	}
}
