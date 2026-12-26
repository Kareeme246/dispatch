package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
)

func modelValues(w *dispatchWizard) []string {
	var out []string
	for _, opt := range w.optionsForStep(stepModel) {
		out = append(out, opt.Value)
	}
	return out
}

func TestWizardShowsCachedModelsWhileRefreshing(t *testing.T) {
	stdout, runErr := "", errors.New("offline")
	runner := &fakeRunner{
		paths: map[string]string{"agy": "/bin/agy"},
		runFn: func(context.Context, string, string, ...string) ([]byte, []byte, error) {
			return []byte(stdout), nil, runErr
		},
	}
	reg := harness.NewRegistry(config.DefaultConfig(t.TempDir()), runner)
	info := agyInfo()
	info.Models = nil
	pickAgy := func() (*dispatchWizard, func()) {
		w := newOptionsWizard(t, info)
		w.harnessReg = reg
		pickOption(t, w, string(model.TaskImplement))
		w.update(keyPress("enter"))
		_, _, _, cmd := w.selectOption(w.optionsForStep(stepHarness)[0])
		return w, func() { w.update(cmd()) }
	}
	view := func(w *dispatchWizard) string {
		return strings.Join(w.renderVerticalAccordion(defaultStyles(), 80, 24, "*"), "\n")
	}

	w, finish := pickAgy()
	if got := view(w); !strings.Contains(got, "* discovering") {
		t.Fatalf("expected discovering without a cache:\n%s", got)
	}
	stdout, runErr = "model-a\nmodel-b\n", nil
	finish()
	if got := view(w); strings.Contains(got, "discovering") || !strings.Contains(got, "model-b") {
		t.Fatalf("expected discovered models and no spinner:\n%s", got)
	}

	w, finish = pickAgy()
	if got := view(w); !strings.Contains(got, "* refreshing") || !strings.Contains(got, "model-b") {
		t.Fatalf("expected cached models while refreshing:\n%s", got)
	}
	w.cursor = slices.Index(modelValues(w), "model-b")
	stdout = "model-new\nmodel-a\nmodel-b\n"
	finish()
	if got := modelValues(w)[w.cursor]; got != "model-b" || !slices.Contains(modelValues(w), "model-new") {
		t.Fatalf("cursor on %q in %v, want model-b", got, modelValues(w))
	}

	w, finish = pickAgy()
	before := modelValues(w)
	runErr = errors.New("offline")
	finish()
	if got := modelValues(w); w.loadingModel || !slices.Equal(got, before) {
		t.Fatalf("failed refresh changed the list to %v, want %v", got, before)
	}
}

func TestWizardDropsEffortWhenRefreshShowsModelRejectsIt(t *testing.T) {
	info := agyInfo()
	info.Models = nil
	w := newOptionsWizard(t, info)
	pickOption(t, w, string(model.TaskImplement))
	pickOption(t, w, "agy")
	w.editingCustomModel = true
	w.customModelInput.SetValue("gemini-pro-orchestrator")
	w.update(keyPress("enter"))
	if w.currentStep() != stepEffort {
		t.Fatalf("unknown model should offer effort, got %q", w.stepTitle(w.currentStep()))
	}
	pickOption(t, w, "low")
	pickOption(t, w, string(model.SubagentsNone))
	w.update(wizardModelsLoadedMsg{harness: "agy", models: []string{"gemini-pro-orchestrator"}})
	if w.currentStep() != stepTargetHost || w.req.Effort != "" || slices.Contains(w.steps, stepEffort) {
		t.Fatalf("step %q effort %q steps %v", w.stepTitle(w.currentStep()), w.req.Effort, w.steps)
	}
}
