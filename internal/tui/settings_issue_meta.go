package tui

import (
	"fmt"

	"github.com/Kareeme246/dispatch/internal/config"
)

const (
	workflowRowReview    = 1
	workflowRowMerge     = 2
	workflowRowIssueMeta = 3
	workflowRows         = 4
)

func (m *harnessSettingsModal) toggleIssueMetaStyle() bool {
	cfg := m.workflow.cfg
	previous := cfg.UI.IssueMetaStyle
	next := config.IssueMetaLabel
	if previous == config.IssueMetaLabel {
		next = config.IssueMetaBadge
	}
	cfg.UI.IssueMetaStyle = next
	if err := cfg.Save(); err != nil {
		cfg.UI.IssueMetaStyle = previous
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
