package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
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
}

func (d *Daemon) PollStatuses(ctx context.Context) error {
	return d.pollStatuses(ctx, true)
}

func (d *Daemon) pollStatuses(ctx context.Context, forceAll bool) error {
	if ctx == nil {
		ctx = context.Background()
	}

	d.pollMu.Lock()
	runs, err := d.store.ListActiveRuns()
	d.pollMu.Unlock()
	if err != nil {
		return err
	}

	now := d.now()
	byHost := make(map[string][]model.Run)
	hostOrder := make([]string, 0)
	for _, r := range runs {
		if strings.TrimSpace(r.RexBlockID) == "" && !awaitsWindowReattach(r) {
			continue
		}
		rh := d.resolveRunRexHost(r)
		if _, seen := byHost[rh]; !seen {
			hostOrder = append(hostOrder, rh)
		}
		byHost[rh] = append(byHost[rh], r)
	}

	var (
		wg             sync.WaitGroup
		resMu          sync.Mutex
		reachableHosts = make(map[string]bool)
	)

	for _, rh := range hostOrder {
		hostRuns := byHost[rh]
		rexHost := rh
		wg.Add(1)
		go func() {
			defer wg.Done()
			if d.shouldSkipHostProbe(rexHost, now, forceAll) {
				skipped := make([]runProbeOutcome, 0, len(hostRuns))
				for _, r := range hostRuns {
					skipped = append(skipped, runProbeOutcome{
						runID:          r.ID,
						blockID:        r.RexBlockID,
						skippedBackoff: true,
					})
				}
				d.applyProbeOutcomes(ctx, skipped, now)
				return
			}

			hostOutcomes := make([]runProbeOutcome, 0, len(hostRuns))
			hostReachable := false
			noteUnreachable := func(rest []model.Run, perr error) {
				d.recordHostUnreachable(rexHost, now)
				for _, rem := range rest {
					hostOutcomes = append(hostOutcomes, runProbeOutcome{
						runID:       rem.ID,
						blockID:     rem.RexBlockID,
						unreachable: true,
						probeErr:    perr,
					})
				}
			}
			for i, r := range hostRuns {
				if strings.TrimSpace(r.RexBlockID) == "" {
					winID, blkID, unreachErr := d.findLiveRunWindow(ctx, r, rexHost, r.RexSessionID)
					if unreachErr != nil {
						noteUnreachable(hostRuns[i:], unreachErr)
						break
					}
					hostReachable = true
					hostOutcomes = append(hostOutcomes, runProbeOutcome{
						runID:        r.ID,
						liveWindowID: winID,
						liveBlockID:  blkID,
					})
					continue
				}
				state, perr := d.rex.InspectBlockState(ctx, rexHost, r.RexBlockID)
				if perr != nil {
					unreachable := rex.IsConnectivityError(perr)
					exists := false
					if !unreachable {
						exists, unreachable, _ = d.rex.BlockExists(ctx, rexHost, r.RexBlockID)
					}
					if unreachable {
						noteUnreachable(hostRuns[i:], perr)
						break
					}
					hostReachable = true
					if !exists {
						hostOutcomes = append(hostOutcomes, runProbeOutcome{
							runID:        r.ID,
							blockID:      r.RexBlockID,
							blockMissing: true,
							session:      d.probeSessionID(ctx, r, rexHost, now, true),
						})
					}
					continue
				}

				hostReachable = true
				out := runProbeOutcome{
					runID:   r.ID,
					blockID: r.RexBlockID,
					state:   state,
					session: d.probeSessionID(ctx, r, rexHost, now, state.ProcessExited),
				}
				if state.ProcessExited {
					if full, tail, cerr := d.rex.CaptureTail(ctx, rexHost, r.RexBlockID, maxCapturedOutputLines, maxCapturedOutputBytes); cerr == nil {
						out.capturedFull = full
						out.capturedTail = tail
					}
				}
				hostOutcomes = append(hostOutcomes, out)
			}

			if ctx.Err() != nil {
				return
			}
			if hostReachable {
				d.recordHostReachable(rexHost)
				resMu.Lock()
				reachableHosts[rexHost] = true
				resMu.Unlock()
			}
			d.applyProbeOutcomes(ctx, hostOutcomes, now)
		}()
	}

	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}

	d.drainPendingCleanups(ctx, reachableHosts, forceAll)
	return nil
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
	if isLavishDesignRun(run) {
		d.checkLavishBoard(ctx, run)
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
		run.LastOutputTail = out.capturedTail
	}
	if out.state.ExitCode != nil {
		code := *out.state.ExitCode
		run.ExitCode = &code
	}
	if out.state.ProcessExited {
		_ = d.rex.CloseBlock(ctx, run.RexHost, run.RexBlockID)
		run.RexBlockID = ""
		run.RexWindowID = ""
		if out.state.Crashed {
			run.StopReason = model.StopReasonProcessCrashed
		} else {
			run.StopReason = model.StopReasonProcessExited
		}
		d.settleStoppedRun(ctx, run, stopReason(out.state.Status, out.state.Message), out.state.Crashed)
		return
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

	if wasDisconnected {
		run = d.restoreReconnectedRunLocked(run, prevUnreachCount, out.state.Status, out.state.Message, now)
	} else {
		run = d.noteReconnected(run, prevUnreachCount, out.state.Status, out.state.Message)
	}

	status := out.state.Status
	statusMsg := out.state.Message
	app := out.state.App

	statusChanged := status != "" && status != run.Status
	msgChanged := statusMsg != "" && statusMsg != run.StatusMsg
	if statusChanged || msgChanged || sessionBound {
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

func (d *Daemon) checkLavishBoard(ctx context.Context, run model.Run) {
	boardURL := d.detectLavishBoardURL(ctx, run)
	if boardURL == "" {
		return
	}
	key := run.ID + "|" + boardURL
	d.pollMu.Lock()
	opened := d.openedBoards[key]
	d.openedBoards[key] = true
	d.pollMu.Unlock()
	if opened {
		return
	}
	var (
		fwdURL   string
		fwdErr   error
		fwdDurMS int64
	)
	remote := isRemoteRexHost(run.RexHost)
	if remote {
		fwdStart := time.Now()
		fwdURL, fwdErr = d.rex.ForwardOpen(ctx, run.RexHost, boardURL, false)
		fwdDurMS = time.Since(fwdStart).Milliseconds()
	}
	lavishLevel := "info"
	lavishErr := ""
	if fwdErr != nil {
		lavishLevel = "warn"
		lavishErr = fwdErr.Error()
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:      lavishLevel,
		Component:  "lavish",
		RunID:      run.ID,
		Host:       run.AssignedHost,
		Action:     "lavish.board_opened",
		DurationMS: fwdDurMS,
		Error:      lavishErr,
		Details: map[string]any{
			"board_url":     boardURL,
			"forwarded_url": fwdURL,
			"rex_host":      run.RexHost,
			"remote":        remote,
		},
	})
	now := d.now()
	run.Status = model.RunBlocked
	run.StatusMsg = "awaiting Lavish review: " + boardURL
	if updated, uerr := d.commitRun(run); uerr == nil {
		run = updated
	}
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "lavish.board",
		Status:    model.RunBlocked,
		Message:   run.StatusMsg,
		Source:    "daemon",
	})
	_, _ = d.store.SyncRunArtifacts(run)
	d.broadcastEvent("run.updated", &run)
}
