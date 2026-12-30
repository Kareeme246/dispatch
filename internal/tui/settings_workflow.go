package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/tools"
)

const settingsTabWorkflow settingsTab = settingsTabConnectors + 1

type workflowSettingsState struct {
	cfg             *config.Config
	cursor          int
	sandbox         sandboxSettingsState
	sandboxForm     *sandboxForm
	sandboxFormOpen bool
	serversOpen     bool
	serverCursor    int
	openAddHost     bool
}

type runReviewMsg struct {
	runID string
	res   ipc.StartReviewResult
	err   error
}

func (m *harnessSettingsModal) dispatchSettingsTab(keyMsg tea.KeyMsg) (bool, bool, bool, tea.Cmd, bool) {
	switch m.tab {
	case settingsTabProject:
		c, ch, lo, cmd := m.updateProjectTab(keyMsg)
		return c, ch, lo, cmd, true
	case settingsTabConnectors:
		c, ch, lo, cmd := m.updateConnectorsTab(keyMsg)
		return c, ch, lo, cmd, true
	case settingsTabWorkflow:
		c, ch, lo, cmd := m.updateWorkflowTab(keyMsg)
		return c, ch, lo, cmd, true
	case settingsTabAbout:
		switch keyMsg.String() {
		case "c":
			m.busy = true
			m.busyText = "Checking for dispatch updates..."
			m.statusMsg = ""
			ctx, seq := m.req.begin(requestTimeoutQuick)
			return false, false, false, checkUpdateCmdWithContext(ctx, "settings", seq, m.toolMgr, m.dispatchCachePath(), m.dispatchVersion(), true, nil), true
		case "u", "enter":
			if !m.dispatchUpdateAvailable() {
				switch {
				case m.updateNotice == nil:
					m.statusMsg = "Check for updates first - press c to check"
				case !tools.IsComparableVersion(m.dispatchVersion()):
					m.statusMsg = fmt.Sprintf("Latest release is %s - this build has no release version", m.updateNotice.LatestVersion)
				default:
					m.statusMsg = fmt.Sprintf("dispatch is up to date (latest release %s)", m.updateNotice.LatestVersion)
				}
				return false, false, false, nil, true
			}
			info := m.dispatchInstallInfo()
			if !info.CanSelfUpdate {
				if command := strings.TrimSpace(info.UpdateCommand); command != "" {
					m.statusMsg = "Copied update command"
					return false, false, false, m.copyCommand(command), true
				}
				m.statusMsg = "No update command is available for this install"
				return false, false, false, nil, true
			}
			return false, false, false, m.triggerDispatchUpdate(), true
		}
		return false, false, false, nil, true
	default:
		return false, false, false, nil, false
	}
}

func (m *harnessSettingsModal) updateWorkflowTab(keyMsg tea.KeyMsg) (bool, bool, bool, tea.Cmd) {
	w := m.workflow
	if w == nil {
		return false, false, false, nil
	}
	if handleListNavKey(keyMsg.String(), &w.cursor, workflowRows) {
		return false, false, false, nil
	}
	switch keyMsg.String() {
	case "f":
		return false, false, false, m.openSandboxForm()
	case "enter", " ", "space":
		if w.cursor == workflowRowReplayOnboarding {
			return true, false, true, nil
		}
		if w.cursor == workflowRowServers {
			m.openServersSubView()
			return false, false, false, nil
		}
		if w.cursor == workflowRowSandboxForm {
			return false, false, false, m.openSandboxForm()
		}
		if w.cfg == nil {
			m.errText = "No dispatch config loaded"
			return false, false, false, nil
		}
		switch w.cursor {
		case workflowRowReview, workflowRowMerge:
			return false, m.cycleDeliveryDefault(w.cursor), false, nil
		case workflowRowSandbox:
			changed, cmd := m.nextSandbox()
			return false, changed, false, cmd
		case workflowRowIssueMeta:
			return false, m.toggleIssueMetaStyle(), false, nil
		}
		split := !w.cfg.Hooks.SplitReviewBlock
		if err := w.cfg.Update(func(c *config.Config) { c.Hooks.SplitReviewBlock = split }); err != nil {
			m.errText = fmt.Sprintf("Failed to save config: %v", err)
			return false, false, false, nil
		}
		if w.cfg.Hooks.SplitReviewBlock {
			m.statusMsg = "Split review block enabled (saved)"
		} else {
			m.statusMsg = "Split review block disabled (saved)"
		}
		return false, true, false, nil
	case "o":
		return true, false, true, nil
	}
	return false, false, false, nil
}

func (m *harnessSettingsModal) renderWorkflowTab(st styles, innerWidth int) ([]string, string, string) {
	body := []string{
		st.overlaySection.Render(" workflow & review"),
		st.overlaySubtitle.Render(truncateText(" configure how agent review pipelines launch", innerWidth)),
		"",
	}
	enabled := m.workflow != nil && m.workflow.cfg != nil && m.workflow.cfg.Hooks.SplitReviewBlock
	state := checkDisabledState
	if enabled {
		state = checkEnabledState
	}
	cursor := 0
	if m.workflow != nil {
		cursor = m.workflow.cursor
	}
	label := "split review block"
	descBudget := maxInt(8, innerWidth-len(label)-10)
	desc := truncateText("· start review pipelines in split Rex block", descBudget)
	body = append(body,
		renderOverlayCheckRow(
			st,
			innerWidth,
			state,
			label,
			len(label),
			desc,
			st.overlayMuted.Render(desc),
			cursor == 0,
		),
		"",
		st.overlayMuted.Render(truncateText(" runs no-mistakes in a right split pane alongside the agent block", innerWidth)),
		"",
		m.renderDeliveryDefaultRow(st, innerWidth, workflowRowReview, cursor),
		m.renderDeliveryDefaultRow(st, innerWidth, workflowRowMerge, cursor),
	)
	body = append(body, m.renderSandboxSection(st, innerWidth, cursor == workflowRowSandbox)...)
	body = append(body,
		m.renderSandboxFormRow(st, innerWidth, cursor == workflowRowSandboxForm),
		m.renderServersRow(st, innerWidth, cursor == workflowRowServers),
		"",
		st.overlaySection.Render(" appearance & setup"),
		renderIssueMetaRow(st, innerWidth, m.workflow != nil && m.workflow.cfg != nil && m.workflow.cfg.UI.IssueMetaStyle == config.IssueMetaLabel, cursor == workflowRowIssueMeta),
		"",
		st.overlayMuted.Render(truncateText(" ui.issue_meta_style: badge fills chips, label colors glyph and text", innerWidth)),
		"",
		renderReplayOnboardingRow(st, innerWidth, cursor == workflowRowReplayOnboarding),
	)
	primary := " ↵ toggle "
	switch cursor {
	case workflowRowSandboxForm:
		primary = " ↵ configure "
	case workflowRowServers:
		primary = " ↵ manage "
	case workflowRowReplayOnboarding:
		primary = " ↵ replay onboarding "
	}
	return body, "j/k move · q/e tab · f sandbox form · o replay onboarding", primary
}

func (m *Model) startReviewSelectedRun() tea.Cmd {
	run, ok := m.selectedRunForAction()
	if !ok {
		return nil
	}
	return m.startReviewRun(run)
}

func (m *Model) startReviewRun(run model.Run) tea.Cmd {
	if !run.Status.IsActive() || run.Status == model.RunDisconnected || strings.TrimSpace(run.RexBlockID) == "" {
		m.setToast(fmt.Sprintf("Run %s has no active Rex block to split", run.ID), true)
		return nil
	}
	if refused := refuseReview(m.forRun(run)); refused != "" {
		m.setToast(fmt.Sprintf("Run %s cannot be reviewed here: %s", run.ID, refused), true)
		return nil
	}
	if m.daemon == nil {
		m.setToast("Daemon client unavailable", true)
		return nil
	}
	api := m.daemon
	runID := run.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		res, err := api.StartReview(ctx, ipc.StartReviewParams{ID: runID})
		return runReviewMsg{runID: runID, res: res, err: err}
	}
}

func (m *Model) handleRunReviewMsg(msg runReviewMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.setToast(fmt.Sprintf("Review split failed for %s: %v", msg.runID, msg.err), true)
		return m, nil
	}
	if msg.res.Run.ID != "" {
		m.upsertRun(msg.res.Run)
		if m.runDetail != nil && m.runDetail.run.ID == msg.res.Run.ID {
			m.runDetail.run = msg.res.Run
		}
	}
	if msg.res.AlreadyOpen {
		m.setToast(fmt.Sprintf("Review block %s is already open for %s", msg.res.BlockID, msg.runID), false)
	} else {
		m.setToast(fmt.Sprintf("Started review pipeline in split block %s", msg.res.BlockID), false)
	}
	return m, m.fetchSnapshotCmd()
}

func (m *Model) handleRunProxiedMsg(msg runProxiedMsg) (tea.Model, tea.Cmd) {
	if msg.seq != 0 {
		if !m.finishRunRequest(msg.runID, msg.seq) {
			return m, nil
		}
	} else {
		delete(m.runPending, msg.runID)
	}
	if msg.err != nil {
		m.setToast(fmt.Sprintf("Proxy failed for %s: %v", msg.runID, msg.err), true)
		return m, nil
	}
	note := fmt.Sprintf("Proxied run %s on %s", msg.runID, msg.host)
	if strings.TrimSpace(msg.output) != "" {
		note += " - " + strings.TrimSpace(msg.output)
	}
	m.setToast(note, false)
	if isWebLink(msg.output) {
		return m, m.openURLCmd(strings.TrimSpace(msg.output))
	}
	return m, nil
}

func isWebLink(text string) bool {
	text = strings.TrimSpace(text)
	return strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://")
}
