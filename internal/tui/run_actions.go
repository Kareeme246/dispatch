package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

type runCloseMsg struct {
	run        model.Run
	needsForce bool
	keepReason string
	err        error
}

type closeConfirmOutcome int

const (
	closeConfirmNone closeConfirmOutcome = iota
	closeConfirmDiscard
	closeConfirmSuspend
	closeConfirmCancel
)

type closeConfirmModal struct {
	run        model.Run
	reason     string
	canSuspend bool
}

func newCloseConfirmModal(run model.Run, reason string) *closeConfirmModal {
	r := strings.TrimSpace(reason)
	if r == "" {
		r = "uncommitted or unpushed worktree changes"
	}
	return &closeConfirmModal{
		run:        run,
		reason:     r,
		canSuspend: runCanSuspend(run),
	}
}

func (c *closeConfirmModal) update(msg tea.Msg) (closeConfirmOutcome, bool) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return closeConfirmNone, false
	}
	switch km.String() {
	case "enter", "x":
		return closeConfirmDiscard, true
	case "s":
		if c.canSuspend {
			return closeConfirmSuspend, true
		}
		return closeConfirmNone, false
	case "esc":
		return closeConfirmCancel, true
	default:
		return closeConfirmNone, false
	}
}

func (c *closeConfirmModal) view(st styles, maxWidth int) string {
	boxWidth, innerWidth := resolveOverlayWidths(overlayWidthCompact, maxWidth)
	issueLabel := formatRunIssueBadge(c.run)
	subtitle := c.run.ID
	if c.run.Project != "" {
		subtitle = c.run.Project + " · " + issueLabel + " · " + c.run.ID
	}

	description := worktree.DescribeKeepReason(c.reason)
	title, warning, consequence, action := "worktree has unsaved work", strings.ToUpper(description[:1])+description[1:]+".", "Closing will discard this worktree and move the run to History.", "Close & discard worktree"
	switch {
	case c.run.Status == model.RunProvisioning:
		title, warning, consequence, action = "run is still provisioning", "Run is still provisioning.", "Closing will cancel provisioning and move the run to History.", "Cancel provisioning & close"
	case c.reason == offlineCloseKeepReason || c.run.Status == model.RunDisconnected:
		title, warning, consequence, action = "remote host is unreachable", "Cannot verify worktree or close remote terminal while host is offline.", "Closing cancels locally now and cleans up remotely once the host reconnects.", "Close locally & defer cleanup"
	}
	body := []string{
		st.overlayWarn.Render(" " + truncateText(warning, innerWidth-1)),
		"",
		st.overlayLine.Render(" " + truncateText(consequence, innerWidth-1)),
	}
	if strings.TrimSpace(c.run.WorktreePath) != "" {
		body = append(body, st.overlayMuted.Render(" "+truncateText("Worktree: "+shortenHome(c.run.WorktreePath), innerWidth-1)))
	}
	body = append(body, "")
	body = append(body,
		st.overlayLine.Render(" ")+st.overlayAuto.Render("Enter / x  ")+st.overlayLine.Render(action),
	)
	if c.canSuspend {
		body = append(body,
			st.overlayLine.Render(" ")+st.overlayAuto.Render("s          ")+st.overlayLine.Render("Suspend & keep worktree"),
		)
	}
	body = append(body,
		st.overlayLine.Render(" ")+st.overlayAuto.Render("Esc        ")+st.overlayLine.Render("Cancel"),
	)

	hint := "enter/x close & discard · esc cancel"
	if c.canSuspend {
		hint = "enter/x close & discard · s suspend · esc cancel"
	}

	return renderOverlayFrame(st, overlaySpec{
		title:        title,
		subtitle:     subtitle,
		body:         body,
		hint:         hint,
		primaryLabel: " enter close & discard ",
		cancelLabel:  " esc cancel ",
		minBodyLines: 8,
		boxWidth:     boxWidth,
	})
}

func runCanSuspend(run model.Run) bool {
	return run.Status.IsActive() && run.Status != model.RunProvisioning && run.Status != model.RunDisconnected
}

func (m *runDetailView) canSuspend() bool {
	return runCanSuspend(m.run)
}

func (m *Model) selectedRunForAction() (model.Run, bool) {
	if m.activePane != paneMain || !m.isRunsTab() {
		m.setToast("Select a run on the Agents or History tab first", true)
		return model.Run{}, false
	}
	runs := m.visibleRuns()
	if len(runs) == 0 || m.agentCursor < 0 || m.agentCursor >= len(runs) {
		m.setToast("No agent run selected", true)
		return model.Run{}, false
	}
	return runs[m.agentCursor], true
}

func (m *Model) suspendSelectedRun() tea.Cmd {
	run, ok := m.selectedRunForAction()
	if !ok {
		return nil
	}
	return m.suspendRun(run)
}

func (m *Model) suspendRun(run model.Run) tea.Cmd {
	if run.Status == model.RunParked {
		m.setToast(fmt.Sprintf("Run %s is already suspended (parked)", run.ID), false)
		return nil
	}
	if !runCanSuspend(run) {
		m.setToast(fmt.Sprintf("Run %s (%s) cannot be suspended", run.ID, run.Status), true)
		return nil
	}
	if m.daemon == nil {
		m.setToast("Daemon client unavailable", true)
		return nil
	}
	api := m.daemon
	runID := run.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		updated, err := api.SuspendRun(ctx, runID)
		return runActionMsg{action: "Suspended", run: updated, err: err}
	}
}

func (m *Model) closeSelectedRun() tea.Cmd {
	run, ok := m.selectedRunForAction()
	if !ok {
		return nil
	}
	return m.closeRun(run, false)
}

func (m *Model) closeRun(run model.Run, force bool) tea.Cmd {
	if m.daemon == nil {
		m.setToast("Daemon client unavailable", true)
		return nil
	}
	if run.Status.IsTerminal() && strings.TrimSpace(run.WorktreePath) == "" {
		m.setToast(fmt.Sprintf("Run %s has no worktree left to clean up", run.ID), true)
		return nil
	}
	api := m.daemon
	runID := run.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, err := api.CloseRun(ctx, runID, force)
		return runCloseMsg{
			run:        res.Run,
			needsForce: res.NeedsForce,
			keepReason: res.KeepReason,
			err:        err,
		}
	}
}

func (m *Model) handleRunCloseMsg(msg runCloseMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.setToast(fmt.Sprintf("Close failed: %v", msg.err), true)
		return m, nil
	}
	if msg.needsForce && m.hasOpenModal() {
		m.setToast(fmt.Sprintf("Run %s needs confirmation to close; press x again once this dialog is closed", msg.run.ID), true)
		return m, nil
	}
	if msg.needsForce {
		m.closeConfirm = newCloseConfirmModal(msg.run, msg.keepReason)
		return m, nil
	}
	m.upsertRun(msg.run)
	m.clampAgentCursor()
	m.setToast(fmt.Sprintf("Closed run %s (%s)", msg.run.ID, msg.run.Status), false)
	return m, m.fetchSnapshotCmd()
}
