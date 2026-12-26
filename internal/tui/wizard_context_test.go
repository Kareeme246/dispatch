package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestWizardContextStepPosition(t *testing.T) {
	for task, before := range map[model.TaskType]wizardStep{
		model.TaskImplement:       stepTask,
		model.TaskDesign:          stepDesignHook,
		model.TaskDesignImplement: stepDesignHook,
	} {
		steps := stepsForTask(task)
		idx := slices.Index(steps, stepContext)
		if idx < 1 || steps[idx-1] != before || steps[idx+1] != stepHarness {
			t.Errorf("%s: context step out of place in %v", task, steps)
		}
	}
}

func TestWizardContextStepCollectsMultilineText(t *testing.T) {
	w := newOptionsWizard(t, agyInfo())
	pickOption(t, w, string(model.TaskImplement))
	view := strings.Join(w.renderVerticalAccordion(defaultStyles(), 80, 24, ""), "\n")
	if !strings.Contains(view, contextQuestion) {
		t.Fatalf("expected the context question:\n%s", view)
	}

	w.update(keyPress("enter"))
	if w.currentStep() != stepHarness || w.req.Context != "" {
		t.Fatalf("empty enter: step %q context %q", w.stepTitle(w.currentStep()), w.req.Context)
	}
	w.update(keyPress("esc"))
	for _, key := range []string{"i", "t", "'", "s", "ctrl+j", "2"} {
		w.update(keyPress(key))
	}
	if cli := formatDispatchCLI(w.previewRequest()); !strings.Contains(cli, `--context $'it\'s\n2'`) {
		t.Fatalf("unexpected CLI preview %q", cli)
	}
	w.update(keyPress("esc"))
	if w.currentStep() != stepTask {
		t.Fatalf("esc should go back to task, got %q", w.stepTitle(w.currentStep()))
	}
	pickOption(t, w, string(model.TaskImplement))
	w.update(keyPress("enter"))
	if w.req.Context != "it's\n2" || w.chosenValue(stepContext) != "it's 2" {
		t.Fatalf("context %q shown as %q", w.req.Context, w.chosenValue(stepContext))
	}
}

func TestRunDetailShowsContext(t *testing.T) {
	st := defaultStyles()
	if got := renderContextSection(st, model.Run{}, 60); got != nil {
		t.Fatalf("expected no section without context, got %v", got)
	}
	run := model.Run{Context: "use the new API\nkeep it small", SubagentsNote: "older note"}
	got := strings.Join(renderContextSection(st, run, 60), "\n")
	for _, want := range []string{"CONTEXT", "use the new API", "keep it small", "older note"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
}
