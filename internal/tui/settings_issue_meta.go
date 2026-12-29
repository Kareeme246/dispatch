package tui

import (
	"fmt"

	"github.com/Kareeme246/dispatch/internal/config"
)

const (
	workflowRowReview           = 1
	workflowRowMerge            = 2
	workflowRowSandbox          = 3
	workflowRowSandboxForm      = 4
	workflowRowServers          = 5
	workflowRowIssueMeta        = 6
	workflowRowReplayOnboarding = 7
	workflowRows                = 8
)

func (m *harnessSettingsModal) toggleIssueMetaStyle() bool {
	cfg := m.workflow.cfg
	next := config.IssueMetaLabel
	if cfg.UI.IssueMetaStyle == config.IssueMetaLabel {
		next = config.IssueMetaBadge
	}
	if err := cfg.Update(func(c *config.Config) { c.UI.IssueMetaStyle = next }); err != nil {
		m.errText = fmt.Sprintf("Failed to save config: %v", err)
		return false
	}
	m.statusMsg = fmt.Sprintf("Issue style set to %s (saved)", next)
	return true
}

func renderIssueMetaRow(st styles, innerWidth int, plain bool, selected bool) string {
	style := config.IssueMetaBadge
	if plain {
		style = config.IssueMetaLabel
	}
	label := "issue style"
	desc := truncateText("· "+style, maxInt(8, innerWidth-len(label)-10))
	return renderOverlayCheckRow(st, innerWidth, checkEnabledState, label, len(label), desc, st.overlayMuted.Render(desc), selected)
}
