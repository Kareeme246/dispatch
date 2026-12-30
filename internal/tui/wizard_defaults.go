package tui

import (
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (w *dispatchWizard) canSetDefaultStep(step wizardStep) bool {
	switch step {
	case stepTask, stepDesignHook, stepHarness, stepModel, stepEffort, stepSubagents, stepTargetHost, stepPriority, stepReview, stepMerge:
		return true
	default:
		return false
	}
}

func (w *dispatchWizard) savedDefaultForStep(step wizardStep) (string, bool) {
	if w.cfg == nil {
		return "", false
	}
	switch step {
	case stepTask:
		return string(w.cfg.Defaults.Task), w.cfg.Defaults.Task != ""
	case stepDesignHook:
		return w.cfg.Hooks.DefaultDesign, w.cfg.Hooks.DefaultDesign != ""
	case stepHarness:
		return w.cfg.Defaults.Harness, w.cfg.Defaults.Harness != ""
	case stepModel:
		if strings.TrimSpace(w.cfg.Defaults.Model) != "" {
			return w.cfg.Defaults.Model, true
		}
		return "", false
	case stepEffort:
		return w.cfg.Defaults.Effort, w.cfg.Defaults.Effort != ""
	case stepSubagents:
		return string(w.cfg.Defaults.Subagents), w.cfg.Defaults.Subagents != ""
	case stepTargetHost:
		return w.cfg.Defaults.TargetHost, w.cfg.Defaults.TargetHost != ""
	case stepPriority:
		return string(w.cfg.Defaults.Priority), w.cfg.Defaults.Priority != ""
	case stepReview:
		return w.cfg.Hooks.DefaultReview, w.cfg.Hooks.DefaultReview != ""
	case stepMerge:
		return string(w.cfg.Hooks.DefaultMerge), w.cfg.Hooks.DefaultMerge != ""
	default:
		return "", false
	}
}

func (w *dispatchWizard) isSavedDefault(step wizardStep, value string) bool {
	saved, ok := w.savedDefaultForStep(step)
	return ok && saved == value
}

func (w *dispatchWizard) setDefaultFromCursor() {
	step := w.currentStep()
	if !w.canSetDefaultStep(step) {
		return
	}
	opts := w.optionsForStep(step)
	if w.cursor < 0 || w.cursor >= len(opts) {
		return
	}
	opt := opts[w.cursor]
	if step == stepModel && opt.Value == customModelOption {
		w.defaultNotice = "Enter a custom model id first before saving it as default"
		return
	}
	if w.cfg == nil {
		w.defaultNotice = "No config loaded to save default"
		return
	}
	val := opt.Value
	err := w.cfg.Update(func(c *config.Config) {
		switch step {
		case stepTask:
			c.Defaults.Task = model.TaskType(val)
		case stepDesignHook:
			c.Hooks.DefaultDesign = val
		case stepHarness:
			c.Defaults.Harness = val
		case stepModel:
			c.Defaults.Model = val
		case stepEffort:
			c.Defaults.Effort = val
		case stepSubagents:
			c.Defaults.Subagents = model.SubagentTier(val)
		case stepTargetHost:
			c.Defaults.TargetHost = val
		case stepPriority:
			c.Defaults.Priority = model.Priority(val)
		case stepReview:
			c.Hooks.DefaultReview = val
		case stepMerge:
			c.Hooks.DefaultMerge = model.MergePolicy(val)
		}
	})
	if err != nil {
		w.defaultNotice = fmt.Sprintf("Failed to save default: %v", err)
		return
	}
	w.defaultNotice = fmt.Sprintf("Default %s set to %s (saved)", w.stepTitle(step), opt.Label)
}

func (w *dispatchWizard) resolveDefaultForStep(step wizardStep) string {
	opts := w.optionsForStep(step)
	hasOpt := func(val string) bool {
		for _, opt := range opts {
			if opt.Value == val {
				return true
			}
		}
		return false
	}

	if saved, ok := w.savedDefaultForStep(step); ok {
		if step == stepModel || len(opts) == 0 || hasOpt(saved) {
			return saved
		}
	}

	switch step {
	case stepTask:
		return string(model.TaskDesignImplement)
	case stepDesignHook:
		if len(opts) > 0 {
			return opts[0].Value
		}
		return "lavish-axi"
	case stepHarness:
		for _, h := range w.harnesses {
			if h.Enabled && h.Installed {
				return h.Name
			}
		}
		return ""
	case stepModel:
		return ""
	case stepEffort:
		if hasOpt("high") {
			return "high"
		}
		if len(opts) > 0 {
			return opts[0].Value
		}
		return ""
	case stepSubagents:
		return string(model.SubagentsNone)
	case stepTargetHost:
		return "auto"
	case stepPriority:
		return string(model.PriorityNormal)
	case stepReview:
		if len(opts) > 0 {
			return opts[0].Value
		}
		return model.ReviewAdversarial
	case stepMerge:
		if len(opts) > 0 {
			return opts[0].Value
		}
		return string(model.MergeYolo)
	default:
		return ""
	}
}

func (w *dispatchWizard) finishWithDefaults() {
	if w.currentStep() == stepIssue || w.currentStep() == stepConfirm {
		return
	}

	applyStep := func(step wizardStep) {
		switch step {
		case stepTask:
			w.req.Task = model.TaskType(w.resolveDefaultForStep(stepTask))
		case stepDesignHook:
			w.req.DesignHook = w.resolveDefaultForStep(stepDesignHook)
		case stepHarness:
			w.req.Harness = w.resolveDefaultForStep(stepHarness)
		case stepModel:
			w.req.Model = w.resolveDefaultForStep(stepModel)
		case stepEffort:
			w.req.Effort = w.resolveDefaultForStep(stepEffort)
		case stepSubagents:
			w.req.Subagents = model.SubagentTier(w.resolveDefaultForStep(stepSubagents))
		case stepTargetHost:
			w.req.TargetHost = w.resolveDefaultForStep(stepTargetHost)
		case stepPriority:
			w.req.Priority = model.Priority(w.resolveDefaultForStep(stepPriority))
		case stepReview:
			w.req.ReviewMethod = w.resolveDefaultForStep(stepReview)
		case stepMerge:
			w.req.MergePolicy = model.MergePolicy(w.resolveDefaultForStep(stepMerge))
		}
	}

	if w.stepIdx == 0 && w.steps[0] == stepTask {
		w.req.Task = model.TaskType(w.resolveDefaultForStep(stepTask))
	} else if w.req.Task == "" {
		w.req.Task = model.TaskType(w.resolveDefaultForStep(stepTask))
	}
	w.syncEffortStep()
	if w.req.Task == model.TaskImplement {
		w.req.DesignHook = ""
	}
	if w.req.Task == model.TaskDesign {
		w.req.ReviewMethod, w.req.MergePolicy = "", ""
	}

	for i := w.stepIdx; i < len(w.steps); i++ {
		step := w.steps[i]
		if step == stepContext || step == stepIssue || step == stepConfirm {
			continue
		}
		applyStep(step)
	}
	w.syncEffortStep()
	w.stepIdx = len(w.steps) - 1
	w.defaultNotice = "Filled remaining steps with defaults"
	w.syncCursorForCurrentStep()
}

func (w *dispatchWizard) defaultKeyHints() []string {
	var hints []string
	if w.canSetDefaultStep(w.currentStep()) {
		if k := w.keys.first(ctxWizard, actWizardSetDefault); k != "" {
			hints = append(hints, keyHint(keyText(k), "set default"))
		}
	}
	if w.currentStep() != stepIssue && w.currentStep() != stepContext && w.currentStep() != stepConfirm && !w.editingCustomModel {
		if k := w.keys.first(ctxWizard, actWizardFinishDefaults); k != "" {
			hints = append(hints, keyHint(keyText(k), "finish w/ defaults"))
		}
	}
	return hints
}
