package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

type runCloser interface {
	SuspendRun(ctx context.Context, id string) (model.Run, error)
	CloseRun(ctx context.Context, id string, force bool) (ipc.CloseRunResult, error)
	CloseRunWithOptions(ctx context.Context, params ipc.CloseRunParams) (ipc.CloseRunResult, error)
	ReleaseRun(ctx context.Context, params ipc.ReleaseRunParams) (ipc.CloseRunResult, error)
}

type releaseConfirmModal struct {
	run     model.Run
	blocker string
}

func mergeSummary(policy model.MergePolicy) string {
	switch policy {
	case model.MergeYolo:
		return "YOLO (agent merges)"
	case model.MergeHuman:
		return "human review (PR stays open)"
	default:
		return string(policy)
	}
}

func (m *Model) requestClose(run model.Run) tea.Cmd {
	if run.CanReleaseAgent() || run.Status == model.RunAwaitingMerge {
		m.releaseConfirm = &releaseConfirmModal{run: run}
		return nil
	}
	return m.closeRun(run, false)
}

func (m *Model) updateReleaseConfirm(msg tea.Msg) tea.Cmd {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	dialog := m.releaseConfirm
	switch km.String() {
	case "enter", "x":
		if dialog.awaiting() && km.String() == "x" {
			return nil
		}
		m.releaseConfirm = nil
		if dialog.awaiting() {
			return nil
		}
		return m.releaseRun(dialog.run, dialog.blocker != "")
	case "d":
		m.releaseConfirm = nil
		return m.closeRun(dialog.run, false)
	case "esc":
		m.releaseConfirm = nil
	}
	return nil
}

func (m *Model) releaseRun(run model.Run, force bool) tea.Cmd {
	if m.daemon == nil {
		m.setToast("Daemon client unavailable", true)
		return nil
	}
	api := m.daemon
	runID := run.ID
	ctx, seq := m.beginRunRequest(runID, "releasing...", requestTimeoutRunAction)
	return func() tea.Msg {
		res, err := api.ReleaseRun(ctx, ipc.ReleaseRunParams{ID: runID, Force: force})
		return runCloseMsg{runID: runID, seq: seq, run: res.Run, needsForce: res.NeedsForce, keepReason: res.KeepReason, released: true, err: err}
	}
}

func (m *Model) handleReleased(msg runCloseMsg) (tea.Model, tea.Cmd) {
	if msg.needsForce {
		if m.hasOpenModal() {
			m.setToast(fmt.Sprintf("Run %s needs confirmation to close its agent; press x again once this dialog is closed", msg.run.ID), true)
			return m, nil
		}
		m.releaseConfirm = &releaseConfirmModal{run: msg.run, blocker: msg.keepReason}
		return m, nil
	}
	m.upsertRun(msg.run)
	m.clampAgentCursor()
	note := fmt.Sprintf("Closed the agent for %s · tracking PR #%d", formatRunIssueBadge(msg.run), msg.run.PRNumber)
	if msg.run.Status != model.RunAwaitingMerge {
		note = fmt.Sprintf("Closed run %s (%s)", msg.run.ID, strings.TrimSpace(msg.run.StatusMsg))
	}
	m.setToast(note, false)
	return m, m.fetchSnapshotCmd()
}

func (c *releaseConfirmModal) awaiting() bool {
	return c.run.Status == model.RunAwaitingMerge
}

type releaseText struct {
	title, explain, keep, stop, hint, primary, cancel string
}

func (c *releaseConfirmModal) text() releaseText {
	switch {
	case c.awaiting():
		return releaseText{
			title:   "stop tracking PR?",
			explain: "The agent is closed. Dispatch finishes this run on its own when the PR merges.",
			keep:    "Keep tracking PR",
			stop:    "Stop tracking PR & clean up " + c.run.WorkspaceKind(),
			hint:    "enter/esc keep tracking · d stop tracking",
			primary: " enter keep tracking ",
			cancel:  "",
		}
	case c.run.Status == model.RunParked:
		return releaseText{
			title:   "close run?",
			explain: "The agent has stopped. Dispatch can keep the " + c.run.WorkspaceKind() + " and finish this run when the PR merges.",
			keep:    "Keep tracking PR",
			stop:    "Close run and stop tracking PR",
			hint:    "enter/x keep tracking · d stop tracking · esc cancel",
			primary: " enter keep tracking ",
			cancel:  " esc cancel ",
		}
	default:
		return releaseText{
			title:   "close agent?",
			explain: "Closing the agent frees its host slot. The " + c.run.WorkspaceKind() + " stays, and this run finishes when the PR merges.",
			keep:    "Close agent, keep tracking PR",
			stop:    "Close agent and stop tracking PR",
			hint:    "enter/x keep tracking · d stop tracking · esc cancel",
			primary: " enter close agent ",
			cancel:  " esc cancel ",
		}
	}
}

func (c *releaseConfirmModal) warning() string {
	switch {
	case c.blocker == offlineCloseKeepReason:
		return "Rex is not answering, so the agent cannot be closed right now."
	case c.blocker != "":
		reason := worktree.DescribeKeepReason(c.run.WorkspaceKind(), c.blocker)
		return strings.ToUpper(reason[:1]) + reason[1:] + ". It stays in the " + c.run.WorkspaceKind() + " but is not in the PR."
	case c.run.PRProblem != "":
		return c.run.PRProblem + "."
	default:
		return fmt.Sprintf("PR #%d is open and waiting for human review.", c.run.PRNumber)
	}
}

func (c *releaseConfirmModal) view(st styles, maxWidth int, maxHeight int) string {
	boxWidth, innerWidth := resolveOverlayWidths(overlayWidthCompact, maxWidth)
	text := c.text()
	textBudget := maxInt(10, innerWidth-2)
	var body []string
	for _, line := range wrapText(c.warning(), textBudget) {
		body = append(body, st.overlayWarn.Render(" "+line))
	}
	body = append(body, "")
	for _, line := range wrapText(text.explain, textBudget) {
		body = append(body, st.overlayLine.Render(" "+line))
	}
	body = append(body, "")
	row := func(key, label string) {
		body = append(body, st.overlayLine.Render(" ")+st.overlayAuto.Render(fmt.Sprintf("%-11s", key))+st.overlayLine.Render(label))
	}
	if c.awaiting() {
		row("Enter / Esc", " "+text.keep)
		row("d", " "+text.stop)
	} else {
		row("Enter / x", text.keep)
		row("d", text.stop)
		row("Esc", "Cancel")
	}
	body = append(body, "")
	subtitle := formatRunIssueBadge(c.run) + " · " + c.run.ID
	if c.run.Project != "" {
		subtitle = c.run.Project + " · " + subtitle
	}
	return renderOverlayFrame(st, overlaySpec{
		title:        text.title,
		subtitle:     subtitle,
		body:         body,
		hint:         text.hint,
		primaryLabel: text.primary,
		cancelLabel:  text.cancel,
		minBodyLines: 8,
		boxWidth:     boxWidth,
		maxHeight:    maxHeight,
	})
}
