package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"context"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
	"time"
)

type runCloseMsg struct {
	runID       string
	seq         int
	run         model.Run
	needsForce  bool
	keepReason  string
	savedBranch string
	released    bool
	err         error
}

type closeConfirmOutcome int

const (
	closeConfirmNone closeConfirmOutcome = iota
	closeConfirmDiscard
	closeConfirmSaveBranch
	closeConfirmSuspend
	closeConfirmCancel
)

type closeConfirmModal struct {
	run        model.Run
	reason     string
	canSuspend bool
	canSave    bool
}

func newCloseConfirmModal(run model.Run, reason string) *closeConfirmModal {
	r := strings.TrimSpace(reason)
	if r == "" {
		r = "uncommitted or unpushed worktree changes"
	}
	canSave := strings.TrimSpace(run.WorktreePath) != "" &&
		run.Status != model.RunProvisioning &&
		run.Status != model.RunDisconnected &&
		r != offlineCloseKeepReason
	return &closeConfirmModal{
		run:        run,
		reason:     r,
		canSuspend: runCanSuspend(run),
		canSave:    canSave,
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
	case "b":
		if c.canSave {
			return closeConfirmSaveBranch, true
		}
		return closeConfirmNone, false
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

func (c *closeConfirmModal) view(st styles, maxWidth int, maxHeight int) string {
	boxWidth, innerWidth := resolveOverlayWidths(overlayWidthCompact, maxWidth)
	issueLabel := formatRunIssueBadge(c.run)
	subtitle := c.run.ID
	if c.run.Project != "" {
		subtitle = c.run.Project + " · " + issueLabel + " · " + c.run.ID
	}

	description := worktree.DescribeKeepReason(c.reason)
	title := "worktree has unsaved work"
	warning := strings.ToUpper(description[:1]) + description[1:] + "."
	consequence := "Closing will discard this worktree and move the run to History."
	action := "Close & discard worktree"
	hintAction := "close & discard"
	primaryLabel := " enter close & discard "
	switch {
	case c.run.Status == model.RunProvisioning:
		title = "run is still provisioning"
		warning = "Run is still provisioning."
		consequence = "Closing will cancel provisioning and move the run to History."
		action = "Cancel provisioning & close"
		hintAction = "cancel & close"
		primaryLabel = " enter cancel & close "
	case c.reason == offlineCloseKeepReason || c.run.Status == model.RunDisconnected:
		title = "remote host is unreachable"
		warning = "Cannot verify worktree or close remote terminal while host is offline."
		consequence = "Closing cancels locally now and cleans up remotely once the host reconnects."
		action = "Close locally & defer cleanup"
		hintAction = "close locally & defer cleanup"
		primaryLabel = " enter close locally & defer cleanup "
	}
	textBudget := maxInt(10, innerWidth-2)
	body := make([]string, 0, 12)
	for _, line := range wrapText(warning, textBudget) {
		body = append(body, st.overlayWarn.Render(" "+line))
	}
	body = append(body, "")
	for _, line := range wrapText(consequence, textBudget) {
		body = append(body, st.overlayLine.Render(" "+line))
	}
	if strings.TrimSpace(c.run.WorktreePath) != "" {
		body = append(body, st.overlayMuted.Render(" "+truncateText("Worktree: "+shortenHome(c.run.WorktreePath), innerWidth-1)))
	}
	body = append(body, "")
	body = append(body,
		st.overlayLine.Render(" ")+st.overlayAuto.Render("Enter / x  ")+st.overlayLine.Render(action),
	)
	if c.canSave {
		body = append(body,
			st.overlayLine.Render(" ")+st.overlayAuto.Render("b          ")+st.overlayLine.Render("Save progress to git branch & close"),
		)
	}
	if c.canSuspend {
		body = append(body,
			st.overlayLine.Render(" ")+st.overlayAuto.Render("s          ")+st.overlayLine.Render("Suspend & keep worktree"),
		)
	}
	body = append(body,
		st.overlayLine.Render(" ")+st.overlayAuto.Render("Esc        ")+st.overlayLine.Render("Cancel"),
	)

	hintParts := []string{"enter/x " + hintAction}
	if c.canSave {
		hintParts = append(hintParts, "b save to branch")
	}
	if c.canSuspend {
		hintParts = append(hintParts, "s suspend")
	}
	hintParts = append(hintParts, "esc cancel")
	hint := strings.Join(hintParts, " · ")

	return renderOverlayFrame(st, overlaySpec{
		title:        title,
		subtitle:     subtitle,
		body:         body,
		hint:         hint,
		primaryLabel: primaryLabel,
		cancelLabel:  " esc cancel ",
		minBodyLines: 8,
		boxWidth:     boxWidth,
		maxHeight:    maxHeight,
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
	ctx, seq := m.beginRunRequest(runID, "suspending...", requestTimeoutRunAction)
	return func() tea.Msg {
		updated, err := api.SuspendRun(ctx, runID)
		return runActionMsg{action: "Suspended", runID: runID, seq: seq, run: updated, err: err}
	}
}

func (m *Model) closeSelectedRun() tea.Cmd {
	run, ok := m.selectedRunForAction()
	if !ok {
		return nil
	}
	return m.requestClose(run)
}

func (m *Model) closeRun(run model.Run, force bool) tea.Cmd {
	return m.closeRunWithOptions(run, force, false)
}

func (m *Model) closeRunSaveProgress(run model.Run) tea.Cmd {
	return m.closeRunWithOptions(run, false, true)
}

func (m *Model) closeRunWithOptions(run model.Run, force bool, saveProgress bool) tea.Cmd {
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
	ctx, seq := m.beginRunRequest(runID, "closing...", requestTimeoutRunAction)
	return func() tea.Msg {
		var (
			res ipc.CloseRunResult
			err error
		)
		if saveProgress {
			res, err = api.CloseRunWithOptions(ctx, ipc.CloseRunParams{ID: runID, SaveProgress: true})
		} else {
			res, err = api.CloseRun(ctx, runID, force)
		}
		return runCloseMsg{
			runID:       runID,
			seq:         seq,
			run:         res.Run,
			needsForce:  res.NeedsForce,
			keepReason:  res.KeepReason,
			savedBranch: res.SavedBranch,
			err:         err,
		}
	}
}

func (m *Model) handleRunCloseMsg(msg runCloseMsg) (tea.Model, tea.Cmd) {
	runID := msg.runID
	if runID == "" {
		runID = msg.run.ID
	}
	if msg.seq != 0 {
		if !m.finishRunRequest(runID, msg.seq) {
			return m, nil
		}
	} else {
		delete(m.runPending, runID)
	}
	if msg.err != nil {
		m.setToast(fmt.Sprintf("Close failed: %v", msg.err), true)
		return m, nil
	}
	if msg.run.ID == "" && msg.runID != "" {
		msg.run.ID = msg.runID
	}
	if msg.released {
		return m.handleReleased(msg)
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
	if msg.savedBranch != "" {
		m.setToast(fmt.Sprintf("Closed run %s · saved to %s", msg.run.ID, msg.savedBranch), false)
	} else {
		m.setToast(fmt.Sprintf("Closed run %s (%s)", msg.run.ID, msg.run.Status), false)
	}
	return m, m.fetchSnapshotCmd()
}

type runRequestState struct {
	seq    int
	cancel context.CancelFunc
}

func (m *Model) beginRunRequest(runID, label string, timeout time.Duration) (context.Context, int) {
	if m.runRequests == nil {
		m.runRequests = make(map[string]*runRequestState)
	}
	if m.runPending == nil {
		m.runPending = make(map[string]string)
	}
	st := m.runRequests[runID]
	if st == nil {
		st = &runRequestState{}
		m.runRequests[runID] = st
	}
	if st.cancel != nil {
		st.cancel()
	}
	st.seq++
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	st.cancel = cancel
	m.runPending[runID] = label
	return ctx, st.seq
}

func (m *Model) finishRunRequest(runID string, seq int) bool {
	st := m.runRequests[runID]
	if st == nil || seq == 0 || seq != st.seq {
		return false
	}
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	delete(m.runRequests, runID)
	delete(m.runPending, runID)
	return true
}

func (m *Model) cancelRunRequest(runID string) {
	st := m.runRequests[runID]
	if st == nil {
		return
	}
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	st.seq++
	delete(m.runRequests, runID)
	delete(m.runPending, runID)
}

func (m *Model) runPendingLabel(runID string) string {
	if m.runPending == nil {
		return ""
	}
	return m.runPending[runID]
}
