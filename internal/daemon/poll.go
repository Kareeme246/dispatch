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
	runID               string
	rexHost             string
	skippedBackoff      bool
	unreachable         bool
	blockMissing        bool
	probeErr            error
	state               rex.BlockState
	capturedFull        string
	capturedTail        string
	discoveredSessionID string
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
		if strings.TrimSpace(r.RexBlockID) == "" {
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
		outcomes       = make([]runProbeOutcome, 0, len(runs))
		reachableHosts = make(map[string]bool)
	)

	for _, rh := range hostOrder {
		hostRuns := byHost[rh]
		rexHost := rh
		wg.Add(1)
		go func() {
			defer wg.Done()
			if d.shouldSkipHostProbe(rexHost, now, forceAll) {
				resMu.Lock()
				for _, r := range hostRuns {
					outcomes = append(outcomes, runProbeOutcome{
						runID:          r.ID,
						rexHost:        rexHost,
						skippedBackoff: true,
					})
				}
				resMu.Unlock()
				return
			}

			hostOutcomes := make([]runProbeOutcome, 0, len(hostRuns))
			hostReachable := false
			for i, r := range hostRuns {
				state, perr := d.rex.InspectBlockState(ctx, rexHost, r.RexBlockID)
				if perr != nil {
					unreachable := rex.IsConnectivityError(perr)
					exists := false
					if !unreachable {
						exists, unreachable, _ = d.rex.BlockExists(ctx, rexHost, r.RexBlockID)
					}
					if unreachable {
						d.recordHostUnreachable(rexHost, now)
						for _, rem := range hostRuns[i:] {
							hostOutcomes = append(hostOutcomes, runProbeOutcome{
								runID:       rem.ID,
								rexHost:     rexHost,
								unreachable: true,
								probeErr:    perr,
							})
						}
						break
					}
					hostReachable = true
					if !exists {
						out := runProbeOutcome{
							runID:        r.ID,
							rexHost:      rexHost,
							blockMissing: true,
						}
						if strings.TrimSpace(r.HarnessSessionID) == "" && d.harnesses.NeedsSessionDiscovery(r.Harness) {
							out.discoveredSessionID = d.tryDiscoverSessionID(ctx, r, rexHost, now, true)
						}
						hostOutcomes = append(hostOutcomes, out)
					}
					continue
				}

				hostReachable = true
				out := runProbeOutcome{
					runID:   r.ID,
					rexHost: rexHost,
					state:   state,
				}
				if state.ProcessExited {
					if full, tail, cerr := d.rex.CaptureTail(ctx, rexHost, r.RexBlockID, maxCapturedOutputLines, maxCapturedOutputBytes); cerr == nil {
						out.capturedFull = full
						out.capturedTail = tail
					}
				}
				if strings.TrimSpace(r.HarnessSessionID) == "" && d.harnesses.NeedsSessionDiscovery(r.Harness) {
					out.discoveredSessionID = d.tryDiscoverSessionID(ctx, r, rexHost, now, state.ProcessExited)
				}
				hostOutcomes = append(hostOutcomes, out)
			}

			if hostReachable {
				d.recordHostReachable(rexHost)
			}
			resMu.Lock()
			outcomes = append(outcomes, hostOutcomes...)
			if hostReachable {
				reachableHosts[rexHost] = true
			}
			resMu.Unlock()
		}()
	}

	wg.Wait()

	anySlotFreed := false
	d.pollMu.Lock()
	for _, out := range outcomes {
		run, gerr := d.store.GetRun(out.runID)
		if gerr != nil || !run.Status.IsActive() {
			continue
		}
		if d.applyProbeOutcomeLocked(ctx, run, out, now) {
			anySlotFreed = true
		}
	}
	d.pollMu.Unlock()

	if anySlotFreed {
		d.TriggerTick()
	}

	d.drainPendingCleanups(ctx, reachableHosts, forceAll)
	return nil
}

func (d *Daemon) applyProbeOutcomeLocked(ctx context.Context, run model.Run, out runProbeOutcome, now time.Time) bool {
	if out.skippedBackoff {
		if run.Status == model.RunDisconnected {
			return d.refreshDisconnectedRunLocked(run, now)
		}
		return false
	}

	if out.unreachable {
		if d.inWakeGrace(now) && run.Status != model.RunDisconnected {
			return false
		}
		return d.markRunDisconnectedLocked(run, out.probeErr, now)
	}

	if out.blockMissing {
		delete(d.unreachableCount, run.ID)
		clearDisconnectFields(&run)
		if out.discoveredSessionID != "" && strings.TrimSpace(run.HarnessSessionID) == "" {
			run.HarnessSessionID = out.discoveredSessionID
			d.logDiscoveredSessionID(run, now)
		}
		run.RexBlockID = ""
		run.RexWindowID = ""
		run.StopReason = model.StopReasonBlockVanished
		d.settleStoppedRun(ctx, run, "Rex terminal closed", false)
		return true
	}

	wasDisconnected := run.Status == model.RunDisconnected
	prevUnreachCount := d.unreachableCount[run.ID]
	delete(d.unreachableCount, run.ID)

	sessionBound := false
	if out.discoveredSessionID != "" && strings.TrimSpace(run.HarnessSessionID) == "" {
		run.HarnessSessionID = out.discoveredSessionID
		sessionBound = true
		d.logDiscoveredSessionID(run, now)
	}

	if out.state.ProcessExited || out.state.Status.IsTerminal() {
		clearDisconnectFields(&run)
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
			if strings.TrimSpace(run.RexBlockID) != "" {
				_ = d.rex.CloseBlock(ctx, run.RexHost, run.RexBlockID)
				run.RexBlockID = ""
				run.RexWindowID = ""
			}
			if out.state.Crashed {
				run.StopReason = model.StopReasonProcessCrashed
			} else {
				run.StopReason = model.StopReasonProcessExited
			}
			d.settleStoppedRun(ctx, run, stopReason(out.state.Status, out.state.Message), out.state.Crashed)
			return true
		}
		if out.state.Status == model.RunFailed {
			run.StopReason = model.StopReasonProcessCrashed
		}
		d.handleStoppedStatus(ctx, run, out.state.Status, out.state.Message)
		return true
	}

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

	if !run.Status.IsTerminal() && isLavishDesignRun(run) {
		d.checkLavishBoardLocked(ctx, run)
	}
	return false
}

func (d *Daemon) markRunDisconnectedLocked(run model.Run, probeErr error, now time.Time) bool {
	d.unreachableCount[run.ID]++
	firstTransition := run.Status != model.RunDisconnected
	if firstTransition {
		run.PreDisconnectStatus = run.Status
		run.Status = model.RunDisconnected
		run.DisconnectedAt = &now
		run.DisconnectEscalated = false
	} else if run.DisconnectedAt == nil {
		run.DisconnectedAt = &now
	}

	elapsed := now.Sub(*run.DisconnectedAt)
	grace := d.cfg.Recovery.DisconnectTimeoutDuration()
	escalatedNow := !run.DisconnectEscalated && elapsed >= grace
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
	escalatedNow := !run.DisconnectEscalated && elapsed >= grace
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

func (d *Daemon) checkLavishBoardLocked(ctx context.Context, run model.Run) {
	boardURL := d.detectLavishBoardURL(ctx, run)
	if boardURL == "" {
		return
	}
	key := run.ID + "|" + boardURL
	if d.openedBoards[key] {
		return
	}
	d.openedBoards[key] = true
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
	if updated, uerr := d.store.UpdateRun(run); uerr == nil {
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
