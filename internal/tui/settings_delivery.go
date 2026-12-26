package tui

import (
	"fmt"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func deliveryDefaultOptions(m *harnessSettingsModal, row int) ([]wizardOption, string) {
	if m.workflow == nil || m.workflow.cfg == nil {
		return nil, ""
	}
	cfg := m.workflow.cfg
	if row == workflowRowReview {
		return (&dispatchWizard{cfg: cfg}).reviewOptions(), cfg.Hooks.DefaultReview
	}
	return mergeOptions(), string(cfg.Hooks.DefaultMerge)
}

func (m *harnessSettingsModal) cycleDeliveryDefault(row int) bool {
	options, current := deliveryDefaultOptions(m, row)
	if len(options) == 0 {
		return false
	}
	next := options[0]
	for i, opt := range options {
		if opt.Value == current {
			next = options[(i+1)%len(options)]
		}
	}
	name := "review"
	apply := func(c *config.Config) { c.Hooks.DefaultReview = next.Value }
	if row != workflowRowReview {
		name = "merge"
		apply = func(c *config.Config) { c.Hooks.DefaultMerge = model.MergePolicy(next.Value) }
	}
	if err := m.workflow.cfg.Update(apply); err != nil {
		m.errText = fmt.Sprintf("Failed to save config: %v", err)
		return false
	}
	m.statusMsg = fmt.Sprintf("Default %s set to %s (saved)", name, next.Label)
	return true
}

func (m *harnessSettingsModal) renderDeliveryDefaultRow(st styles, innerWidth, row, cursor int) string {
	label := "default merge "
	if row == workflowRowReview {
		label = "default review"
	}
	options, value := deliveryDefaultOptions(m, row)
	for _, opt := range options {
		if opt.Value == value {
			value = opt.Label
			break
		}
	}
	desc := truncateText("· "+value, maxInt(8, innerWidth-len(label)-10))
	return renderOverlayCheckRow(st, innerWidth, checkEnabledState, label, len(label), desc, st.overlayMuted.Render(desc), cursor == row)
}
