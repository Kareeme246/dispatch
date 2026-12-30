package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/approval"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
	"github.com/Kareeme246/dispatch/internal/store"
)

type runProbeOutcome struct {
	runID          string
	blockID        string
	skippedBackoff bool
	unreachable    bool
	blockMissing   bool
	liveWindowID   string
	liveBlockID    string
	probeErr       error
	state          rex.BlockState
	capturedFull   string
	capturedTail   string
	session        sessionProbe
	boardURL       string
	boardState     lavishReviewState
	actions        []model.RunAction
}

func (d *Daemon) PollStatuses(ctx context.Context) error {
	return d.pollStatuses(ctx, true)
}

func (d *Daemon) pollStatuses(ctx context.Context, forceAll bool) error {
	if ctx == nil {
		ctx = context.Background()
	}

	d.checkWakeJump()
	d.pollMu.Lock()
	runs, err := d.runsHere(store.RunFilter{Active: true})
	d.pollMu.Unlock()
	if err != nil {
		return err
	}

	now := d.now()
	watched := make([]model.Run, 0, len(runs))
	for _, r := range runs {
		if strings.TrimSpace(r.RexBlockID) != "" || awaitsWindowReattach(r) {
			watched = append(watched, r)
		}
	}
	outcomes, reached := d.probeRuns(ctx, watched, now, forceAll)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if reached {
		d.recordHostReachable("")
	}
	d.applyProbeOutcomes(ctx, outcomes, now)
	d.tendSandboxes(ctx, outcomes)
	d.pruneRunActions()
	return nil
}

func (d *Daemon) probeRuns(ctx context.Context, runs []model.Run, now time.Time, forceAll bool) (outcomes []runProbeOutcome, reached bool) {
	if d.shouldSkipHostProbe("", now, forceAll) {
		for _, r := range runs {
			outcomes = append(outcomes, runProbeOutcome{runID: r.ID, blockID: r.RexBlockID, skippedBackoff: true})
		}
		return outcomes, false
	}
	for i, r := range runs {
		out, err := d.probeRun(ctx, r, now)
		if err != nil {
			d.checkWakeJump()
			d.recordHostUnreachable("", now)
			for _, rest := range runs[i:] {
				outcomes = append(outcomes, runProbeOutcome{runID: rest.ID, blockID: rest.RexBlockID, unreachable: true, probeErr: err})
			}
			return outcomes, reached
		}
		reached = true
		if out.runID != "" {
			outcomes = append(outcomes, out)
		}
	}
	return outcomes, reached
}

func (d *Daemon) probeRun(ctx context.Context, r model.Run, now time.Time) (runProbeOutcome, error) {
	if strings.TrimSpace(r.RexBlockID) == "" {
		windowID, blockID, err := d.findLiveRunWindow(ctx, r, "", r.RexSessionID)
		return runProbeOutcome{runID: r.ID, liveWindowID: windowID, liveBlockID: blockID}, err
	}
	state, err := d.rex.InspectBlockState(ctx, "", r.RexBlockID)
	if err != nil {
		unreachable := rex.IsConnectivityError(err)
		exists := false
		if !unreachable {
			exists, unreachable, _ = d.rex.BlockExists(ctx, "", r.RexBlockID)
		}
		switch {
		case unreachable:
			return runProbeOutcome{}, err
		case exists:
			return runProbeOutcome{}, nil
		}
		return runProbeOutcome{runID: r.ID, blockID: r.RexBlockID, blockMissing: true, session: d.probeSessionID(ctx, r, now, true)}, nil
	}

	state.Message = singleLine(state.Message)
	out := runProbeOutcome{runID: r.ID, blockID: r.RexBlockID, state: state, session: d.probeSessionID(ctx, r, now, state.ProcessExited)}
	if !state.ProcessExited && !state.Status.IsTerminal() {
		out.boardURL, out.boardState, out.actions = d.probeActions(ctx, r, "", state)
	}
	if state.ProcessExited {
		if full, tail, cerr := d.rex.CaptureTail(ctx, "", r.RexBlockID, maxCapturedOutputLines, maxCapturedOutputBytes); cerr == nil {
			out.capturedFull = full
			out.capturedTail = tail
		}
	}
	return out, nil
}

func awaitsWindowReattach(run model.Run) bool {
	return run.Status == model.RunDisconnected && strings.TrimSpace(run.RexBlockID) == "" && strings.TrimSpace(run.RexSessionID) != ""
}

func (d *Daemon) applyProbeOutcomes(ctx context.Context, outcomes []runProbeOutcome, now time.Time) {
	slotFreed := false
	for _, out := range outcomes {
		if d.applyProbeOutcome(ctx, out, now) {
			slotFreed = true
		}
	}
	if slotFreed {
		d.TriggerTick()
	}
}

func (d *Daemon) applyProbeOutcome(ctx context.Context, out runProbeOutcome, now time.Time) bool {
	release, ok := d.tryBackgroundRunOp(out.runID)
	if !ok {
		return false
	}
	defer release()

	d.pollMu.Lock()
	run, err := d.store.GetRun(out.runID)
	if err != nil || !run.Status.IsActive() || run.RexBlockID != out.blockID || (out.blockID == "" && !awaitsWindowReattach(run)) {
		d.pollMu.Unlock()
		return false
	}

	switch {
	case out.skippedBackoff:
		defer d.pollMu.Unlock()
		return run.Status == model.RunDisconnected && d.refreshDisconnectedRunLocked(run, now)

	case out.unreachable:
		defer d.pollMu.Unlock()
		if d.inWakeGrace(now) && run.Status != model.RunDisconnected {
			return false
		}
		return d.markRunDisconnectedLocked(run, out.probeErr, now)

	case out.liveBlockID != "":
		defer d.pollMu.Unlock()
		d.attachLiveWindowLocked(run, out, now)
		return false

	case out.blockID == "":
		defer d.pollMu.Unlock()
		delete(d.unreachableCount, run.ID)
		clearDisconnectFields(&run)
		d.requeueInterruptedRun(run, d.resolveRunRexHost(run), "re-queued after host reconnected", now)
		return true

	case out.blockMissing || out.state.ProcessExited || out.state.Status.IsTerminal():
		delete(d.unreachableCount, run.ID)
		d.pollMu.Unlock()
		d.settleProbedStop(ctx, run, out, now)
		return true
	}

	run = d.applyLiveStateLocked(run, out, now)
	d.pollMu.Unlock()
	if out.boardURL != "" {
		d.checkLavishBoard(run, out.boardURL, out.boardState)
	}
	return false
}

func (d *Daemon) settleProbedStop(ctx context.Context, run model.Run, out runProbeOutcome, now time.Time) {
	clearDisconnectFields(&run)
	d.takeRunSeen(run.ID)
	d.bindSessionProbe(&run, out.session, now)
	if out.blockMissing {
		run.RexBlockID = ""
		run.RexWindowID = ""
		run.StopReason = model.StopReasonBlockVanished
		d.settleStoppedRun(ctx, run, "Rex terminal closed", false)
		return
	}

	run.LastSeenAt = &now
	if out.capturedFull != "" && strings.TrimSpace(run.RunDir) != "" {
		_ = os.WriteFile(filepath.Join(run.RunDir, lastOutputFileName), []byte(out.capturedFull+"\n"), 0o644)
	}
	if out.capturedTail != "" {
		run.LastOutputTail = approval.Sanitize(out.capturedTail)
	}
	if out.state.ExitCode != nil {
		code := *out.state.ExitCode
		run.ExitCode = &code
	}
	if out.state.ProcessExited {
		_ = d.rex.CloseBlock(ctx, run.RexHost, run.RexBlockID)
		run.RexBlockID = ""
		run.RexWindowID = ""
		run.StopReason = model.StopReasonProcessExited
	}
	if out.state.Status == model.RunFailed {
		run.StopReason = model.StopReasonProcessCrashed
	}
	d.handleStoppedStatus(ctx, run, out.state.Status, out.state.Message)
}

func (d *Daemon) applyLiveStateLocked(run model.Run, out runProbeOutcome, now time.Time) model.Run {
	wasDisconnected := run.Status == model.RunDisconnected
	prevUnreachCount := d.unreachableCount[run.ID]
	delete(d.unreachableCount, run.ID)
	d.noteRunSeen(run.ID, now)
	sessionBound := d.bindSessionProbe(&run, out.session, now)
	actionsChanged := setRunActions(&run, out, now)
	refusal := d.sendRefusal(run, out.state)
	refusalChanged := refusal != run.SendRefusal
	run.SendRefusal = refusal

	if wasDisconnected {
		run = d.restoreReconnectedRunLocked(run, prevUnreachCount, out.state.Status, out.state.Message, now)
	} else {
		run = d.noteReconnected(run, prevUnreachCount, out.state.Status, out.state.Message)
	}

	status := out.state.Status
	statusMsg := out.state.Message
	app := out.state.App
	if !out.state.Reported && isDaemonLavishBlock(run) && boardStateNotWaiting(out.boardState) {
		status = model.RunWorking
		statusMsg = string(model.RunWorking)
	}

	statusChanged := status != "" && status != run.Status
	msgChanged := statusMsg != "" && statusMsg != run.StatusMsg
	if statusChanged || msgChanged || sessionBound || actionsChanged || refusalChanged {
		prevStatus := run.Status
		if status != "" {
			run.Status = status
		}
		if statusMsg != "" {
			run.StatusMsg = statusMsg
		} else if statusChanged {
			run.StatusMsg = string(run.Status)
		}
		run.LastSeenAt = &now

		if updated, uerr := d.store.UpdateRun(run); uerr == nil {
			run = updated
		}

		if statusChanged || msgChanged {
			evMsg := run.StatusMsg
			if app != "" && !strings.Contains(evMsg, app) {
				if evMsg != "" {
					evMsg = app + ": " + evMsg
				} else {
					evMsg = app
				}
			}

			_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
				Timestamp: now,
				RunID:     run.ID,
				Type:      "status",
				Status:    run.Status,
				Message:   evMsg,
				Source:    "osc7501",
			})

			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:     "info",
				Component: "osc7501",
				RunID:     run.ID,
				Host:      run.AssignedHost,
				Action:    "osc7501.transition",
				Details: map[string]any{
					"from_status": string(prevStatus),
					"to_status":   string(run.Status),
					"app":         app,
					"message":     evMsg,
				},
			})

			if run.Status == model.RunFinished || run.Status == model.RunBlocked || run.Status == model.RunIdle {
				_, _ = d.store.SyncRunArtifacts(run)
			}
			if statusChanged && run.Status == model.RunIdle && (prevStatus == model.RunWorking || prevStatus == model.RunBlocked) {
				d.TriggerDeliveryCheck(run.ID)
			}
		}

		d.broadcastEvent("run.updated", &run)
	}

	return run
}

func (d *Daemon) attachLiveWindowLocked(run model.Run, out runProbeOutcome, now time.Time) {
	attempts := d.unreachableCount[run.ID]
	delete(d.unreachableCount, run.ID)
	recordAgentBlock(&run, out.liveWindowID, out.liveBlockID)
	if run.StartedAt == nil {
		run.StartedAt = &now
	}
	d.restoreReconnectedRunLocked(run, attempts, "", "", now)
}

func (d *Daemon) markRunDisconnectedLocked(run model.Run, probeErr error, now time.Time) bool {
	d.unreachableCount[run.ID]++
	firstTransition := run.Status != model.RunDisconnected
	if firstTransition {
		run.PreDisconnectStatus = run.Status
		run.Status = model.RunDisconnected
		run.DisconnectedAt = &now
		run.DisconnectEscalated = false
		if seen, ok := d.takeRunSeen(run.ID); ok {
			run.LastSeenAt = &seen
		}
	} else if run.DisconnectedAt == nil {
		run.DisconnectedAt = &now
	}

	elapsed := now.Sub(*run.DisconnectedAt)
	grace := d.cfg.Recovery.DisconnectTimeoutDuration()
	escalatedNow := !run.DisconnectEscalated && elapsed >= grace && !d.inWakeGrace(now)
	if escalatedNow {
		run.DisconnectEscalated = true
	}

	hostLabel := d.runHost(run)
	nextMsg := formatDisconnectStatusMsg(hostLabel, elapsed, run.DisconnectEscalated)
	changed := firstTransition || escalatedNow || run.StatusMsg != nextMsg
	run.StatusMsg = nextMsg

	if changed {
		if updated, uerr := d.store.UpdateRun(run); uerr == nil {
			run = updated
		}
		if firstTransition {
			errText := ""
			if probeErr != nil {
				errText = probeErr.Error()
			}
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:     "warn",
				Component: "rex",
				RunID:     run.ID,
				Host:      run.AssignedHost,
				Action:    "rex.disconnected",
				Error:     errText,
				Details: map[string]any{
					"rex_host":              run.RexHost,
					"block_id":              run.RexBlockID,
					"pre_disconnect_status": string(run.PreDisconnectStatus),
					"unreachable_count":     d.unreachableCount[run.ID],
				},
			})
			_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
				Timestamp: now,
				RunID:     run.ID,
				Type:      "disconnected",
				Status:    model.RunDisconnected,
				Message:   run.StatusMsg,
				Source:    "daemon",
			})
		}
		if escalatedNow {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:     "warn",
				Component: "recovery",
				RunID:     run.ID,
				Host:      run.AssignedHost,
				Action:    "rex.disconnect_escalated",
				Details: map[string]any{
					"rex_host":        run.RexHost,
					"elapsed_seconds": int(elapsed.Seconds()),
					"grace_seconds":   int(grace.Seconds()),
				},
			})
			_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
				Timestamp: now,
				RunID:     run.ID,
				Type:      "disconnected_timeout",
				Status:    model.RunDisconnected,
				Message:   run.StatusMsg,
				Source:    "daemon",
			})
		}
		d.broadcastEvent("run.updated", &run)
	}
	return escalatedNow
}

func (d *Daemon) refreshDisconnectedRunLocked(run model.Run, now time.Time) bool {
	if run.DisconnectedAt == nil {
		return false
	}
	elapsed := now.Sub(*run.DisconnectedAt)
	grace := d.cfg.Recovery.DisconnectTimeoutDuration()
	escalatedNow := !run.DisconnectEscalated && elapsed >= grace && !d.inWakeGrace(now)
	if escalatedNow {
		run.DisconnectEscalated = true
	}
	nextMsg := formatDisconnectStatusMsg(d.runHost(run), elapsed, run.DisconnectEscalated)
	if !escalatedNow && run.StatusMsg == nextMsg {
		return false
	}
	run.StatusMsg = nextMsg
	if updated, uerr := d.store.UpdateRun(run); uerr == nil {
		run = updated
	}
	if escalatedNow {
		_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
			Timestamp: now,
			RunID:     run.ID,
			Type:      "disconnected_timeout",
			Status:    model.RunDisconnected,
			Message:   run.StatusMsg,
			Source:    "daemon",
		})
	}
	d.broadcastEvent("run.updated", &run)
	return escalatedNow
}

func (d *Daemon) restoreReconnectedRunLocked(run model.Run, attempts int, nextStatus model.RunStatus, nextMsg string, now time.Time) model.Run {
	restored := nextStatus
	if restored == "" {
		restored = run.PreDisconnectStatus
	}
	if restored == "" || restored == model.RunDisconnected {
		restored = model.RunWorking
	}
	clearDisconnectFields(&run)
	run.Status = restored
	run.LastSeenAt = &now
	if strings.TrimSpace(nextMsg) != "" {
		run.StatusMsg = strings.TrimSpace(nextMsg)
	} else {
		run.StatusMsg = string(restored)
	}
	if saved, err := d.store.UpdateRun(run); err == nil {
		run = saved
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "rex",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "rex.reconnected",
		Details: map[string]any{
			"rex_host":          run.RexHost,
			"block_id":          run.RexBlockID,
			"restored_status":   string(run.Status),
			"unreachable_count": attempts,
		},
	})
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "reconnected",
		Status:    run.Status,
		Message:   "reconnected to " + d.runHost(run),
		Source:    "daemon",
	})
	d.broadcastEvent("run.updated", &run)
	d.TriggerDeliveryCheck(run.ID)
	return run
}
