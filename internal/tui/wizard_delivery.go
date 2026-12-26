package tui

import (
	"github.com/Kareeme246/dispatch/internal/model"
)

func (w *dispatchWizard) reviewOptions() []wizardOption {
	if w.cfg == nil || len(w.cfg.Hooks.Review) == 0 {
		return []wizardOption{
			{Value: model.ReviewAdversarial, Label: "Adversarial Review (no-mistakes)"},
			{Value: model.ReviewSelf, Label: "Self-review"},
		}
	}
	out := make([]wizardOption, 0, len(w.cfg.Hooks.Review))
	for _, h := range w.cfg.Hooks.Review {
		label := h.Label
		if label == "" {
			label = h.Name
		}
		out = append(out, wizardOption{Value: h.Name, Label: label})
	}
	return out
}

func mergeOptions() []wizardOption {
	return []wizardOption{
		{Value: string(model.MergeYolo), Label: model.MergeYolo.Label(), Description: "agent merges once review and CI pass"},
		{Value: string(model.MergeHuman), Label: model.MergeHuman.Label(), Description: "PR stays open for you"},
	}
}

func (w *dispatchWizard) desiredDelivery(step wizardStep) string {
	chosen := model.Delivery{Review: w.req.ReviewMethod, Merge: w.req.MergePolicy}
	if w.cfg != nil {
		chosen = chosen.Or(w.cfg.DefaultDelivery())
	}
	if step == stepReview {
		return chosen.Review
	}
	return string(chosen.Merge)
}
