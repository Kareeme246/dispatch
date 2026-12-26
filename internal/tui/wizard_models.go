package tui

import (
	"context"
	"slices"

	tea "charm.land/bubbletea/v2"
)

func (w *dispatchWizard) loadModels() tea.Cmd {
	w.modelOptions = nil
	w.loadingModel = false
	w.modelRefreshErr = false
	w.modelEmpty = false
	if w.harnessReg == nil {
		if info, ok := w.selectedHarnessInfo(); ok {
			w.modelOptions = filterModelList(info.Models)
			w.modelEmpty = len(w.modelOptions) == 0
		}
		return nil
	}
	reg, name := w.harnessReg, w.req.Harness
	w.modelOptions = filterModelList(reg.CachedModels(name))
	w.loadingModel = true
	return func() tea.Msg {
		models, err := reg.RefreshModels(context.Background(), name)
		return wizardModelsLoadedMsg{harness: name, models: models, err: err, empty: err == nil && len(filterModelList(models)) == 0}
	}
}

func (w *dispatchWizard) loadingModelLabel() string {
	if len(w.modelOptions) == 0 {
		return "discovering"
	}
	return "refreshing"
}

func (w *dispatchWizard) handleModelsLoaded(msg wizardModelsLoadedMsg) {
	if msg.harness != w.req.Harness {
		return
	}
	step := w.currentStep()
	highlighted := ""
	if step == stepModel {
		if opts := w.optionsForStep(stepModel); w.cursor >= 0 && w.cursor < len(opts) {
			highlighted = opts[w.cursor].Value
		}
	}
	w.modelOptions = filterModelList(msg.models)
	w.loadingModel = false
	w.modelRefreshErr = msg.err != nil
	w.modelEmpty = msg.empty && msg.err == nil

	if step == stepModel {
		idx := slices.IndexFunc(w.optionsForStep(stepModel), func(opt wizardOption) bool { return opt.Value == highlighted })
		if idx < 0 {
			w.syncCursorForCurrentStep()
			return
		}
		w.cursor = idx
		return
	}
	if slices.Contains(w.steps, stepEffort) {
		w.syncEffortStep()
		if w.currentStep() != step {
			w.syncCursorForCurrentStep()
		}
	}
}
