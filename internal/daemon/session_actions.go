package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

const provisioningKeepReason = "still provisioning"

func (d *Daemon) dispatchSessionRPC(ctx context.Context, req ipc.Request) (ipc.Response, bool) {
	switch req.Method {
	case "run.suspend":
		var params ipc.RunIDParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid run.suspend params: %w", err)), false
		}
		run, err := d.SuspendRun(ctx, params.ID)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(run), false

	case "run.close":
		var params ipc.CloseRunParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid run.close params: %w", err)), false
		}
		res, err := d.CloseRunWithOptions(ctx, params)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(res), false

	case "run.release":
		return d.handleReleaseRPC(ctx, req), false

	case "run.finish":
		var params ipc.FinishRunParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid run.finish params: %w", err)), false
		}
		res, err := d.FinishRun(ctx, params)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(res), false

	case "run.review":
		return d.handleStartReviewRPC(ctx, req), false

	case "run.act", "run.forward":
		return d.handleActionRPC(ctx, req), false

	case "storage.prune":
		return d.handlePruneRPC(ctx, req), false

	case "run.resume_all":
		var params ipc.ResumeAllParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return errResponse(fmt.Errorf("invalid run.resume_all params: %w", err)), false
			}
		}
		res, err := d.ResumeAllRuns(ctx, params.InterruptedOnly)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(res), false

	default:
		return errResponse(fmt.Errorf("unknown method %q", req.Method)), false
	}
}

func (d *Daemon) SuspendRun(ctx context.Context, id string) (model.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runID := strings.TrimSpace(id)
	releaseOp, opErr := d.beginRunOp(ctx, runID, "suspending")
	if opErr != nil {
		return model.Run{}, opErr
	}
	defer releaseOp()

	d.pollMu.Lock()
	run, err := d.store.GetRun(runID)
	d.pollMu.Unlock()
	if err != nil {
		return model.Run{}, err
	}
	if run.Status == model.RunParked {
		return run, nil
	}
	if run.Status == model.RunAwaitingMerge {
		return run, fmt.Errorf("run %s is awaiting merge and has no agent to suspend", run.ID)
	}
	if run.Status == model.RunQueued {
		return run, fmt.Errorf("cannot suspend queued run %s (no worktree to preserve); close it instead", run.ID)
	}
	if run.Status.IsTerminal() {
		return run, fmt.Errorf("cannot suspend run %s in terminal status %s", run.ID, run.Status)
	}
	if run.Status == model.RunProvisioning {
		return run, errStillProvisioning(run)
	}
	if run.Status == model.RunDisconnected {
		return run, fmt.Errorf("cannot suspend disconnected run %s while host is unreachable", run.ID)
	}

	blockID := strings.TrimSpace(run.RexBlockID)
	if err := d.closeRunBlock(ctx, run); err != nil {
		return run, err
	}
	_ = d.closeReviewBlock(ctx, &run)
	reviewBlockID := run.ReviewBlockID

	d.pollMu.Lock()
	if fresh, gerr := d.store.GetRun(run.ID); gerr == nil {
		if fresh.Status.IsTerminal() {
			d.pollMu.Unlock()
			return fresh, fmt.Errorf("cannot suspend run %s in terminal status %s", fresh.ID, fresh.Status)
		}
		run = fresh
	}
	delete(d.unreachableCount, run.ID)
	now := time.Now().UTC()
	clearDisconnectFields(&run)
	run.RexBlockID = ""
	run.RexWindowID = ""
	run.ReviewBlockID = reviewBlockID
	run.Status = model.RunParked
	run.StopReason = model.StopReasonUserSuspend
	run.StatusMsg = "suspended · worktree kept"
	run.ErrorMsg = ""
	run.FinishedAt = nil

	updated, err := d.store.UpdateRun(run)
	d.pollMu.Unlock()
	if err != nil {
		return model.Run{}, err
	}
	run = updated
	d.captureSessionID(ctx, &run)

	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "suspended",
		Status:    model.RunParked,
		Message:   run.StatusMsg,
		Source:    "user",
	})
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "daemon",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "run.suspended",
		Details: map[string]any{
			"closed_block":  blockID != "",
			"block_id":      blockID,
			"worktree_path": run.WorktreePath,
		},
	})
	d.broadcastEvent("run.updated", &run)
	d.TriggerTick()
	return run, nil
}

func (d *Daemon) closeRunBlock(ctx context.Context, run model.Run) error {
	blockID := strings.TrimSpace(run.RexBlockID)
	closeStart := time.Now()
	closeErr := d.closeRunTerminal(ctx, run)
	if closeErr == nil {
		return nil
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:      "warn",
		Component:  "rex",
		RunID:      run.ID,
		Host:       run.AssignedHost,
		Action:     "rex.close_block",
		DurationMS: time.Since(closeStart).Milliseconds(),
		Error:      closeErr.Error(),
		Details:    map[string]any{"rex_host": run.RexHost, "block_id": blockID},
	})
	return fmt.Errorf("close agent terminal %s for run %s: %w", blockID, run.ID, closeErr)
}

func errStillProvisioning(run model.Run) error {
	return fmt.Errorf("run %s is still provisioning; wait for its agent to start, then try again", run.ID)
}

func (d *Daemon) closeProvisioningRun(ctx context.Context, id string, force bool) (ipc.CloseRunResult, error) {
	if !force {
		run, err := d.store.GetRun(id)
		if err != nil {
			return ipc.CloseRunResult{}, err
		}
		if run.Status != model.RunProvisioning {
			return d.closeNonProvisioningRun(ctx, run, false, false)
		}
		return ipc.CloseRunResult{Run: run, NeedsForce: true, KeepReason: provisioningKeepReason}, nil
	}
	run, claimed, isProvActive, claimedAt, err := d.claimUnlaunchedRun(id, "cancelled while provisioning", model.RunProvisioning)
	if err != nil {
		return ipc.CloseRunResult{}, err
	}
	if !claimed {
		return d.closeNonProvisioningRun(ctx, run, force, false)
	}
	preClaim := run
	deferredCleanup := false
	if err := d.closeRunPanes(ctx, &run); err != nil {
		if d.canDeferOfflineClose(run, err) {
			deferredCleanup = true
		} else {
			return ipc.CloseRunResult{Run: d.rollbackClaimedRun(preClaim, claimedAt, false)}, err
		}
	}
	returnedWT := false
	if !deferredCleanup {
		if wt := strings.TrimSpace(run.WorktreePath); wt != "" && !isProvActive {
			if err := d.returnWorktreeDirect(ctx, run, wt, true); err != nil {
				if d.canDeferOfflineClose(run, err) {
					deferredCleanup = true
				} else {
					return ipc.CloseRunResult{Run: d.rollbackClaimedRun(preClaim, claimedAt, true)}, err
				}
			} else {
				returnedWT = true
			}
		}
	}
	closedBlockID := run.RexBlockID
	d.pollMu.Lock()
	if fresh, gerr := d.store.GetRun(id); gerr == nil {
		run = fresh
	}
	now := time.Now().UTC()
	if deferredCleanup {
		run.PendingCleanup = true
		run.PendingWorktreeCleanup = true
		run.StatusMsg = offlineClosedPendingMsg
	} else {
		if run.RexBlockID == closedBlockID {
			run.RexBlockID = ""
			run.RexWindowID = ""
		}
		run.ReviewBlockID = ""
		if returnedWT {
			run.WorktreePath = ""
		}
	}
	updated, uerr := d.store.UpdateRun(run)
	d.pollMu.Unlock()
	if uerr != nil {
		return ipc.CloseRunResult{Run: run}, uerr
	}
	run = updated
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "closed",
		Status:    run.Status,
		Message:   run.StatusMsg,
		Source:    "user",
	})
	d.broadcastEvent("run.updated", &run)
	d.TriggerTick()
	return ipc.CloseRunResult{Run: run}, nil
}

func (d *Daemon) claimUnlaunchedRun(id, msg string, statuses ...model.RunStatus) (run model.Run, claimed, provisioning bool, claimedAt time.Time, err error) {
	d.pollMu.Lock()
	defer d.pollMu.Unlock()
	run, err = d.store.GetRun(id)
	if err != nil || !slices.Contains(statuses, run.Status) {
		return run, false, false, time.Time{}, err
	}
	now := time.Now().UTC()
	cancelled := run
	clearRecoveryFields(&cancelled)
	delete(d.unreachableCount, id)
	cancelled.Status = model.RunCancelled
	cancelled.StatusMsg = msg
	cancelled.ErrorMsg = ""
	cancelled.FinishedAt = &now
	if cancelled, err = d.store.UpdateRun(cancelled); err != nil {
		return run, false, false, time.Time{}, err
	}
	d.broadcastEvent("run.updated", &cancelled)
	return run, true, d.provisioning[id], cancelled.UpdatedAt, nil
}

func (d *Daemon) trackProvisioning(id string) func() {
	d.pollMu.Lock()
	if d.provisioning == nil {
		d.provisioning = make(map[string]bool)
	}
	d.provisioning[id] = true
	d.pollMu.Unlock()
	return func() {
		d.pollMu.Lock()
		delete(d.provisioning, id)
		d.pollMu.Unlock()
	}
}

func (d *Daemon) saveProvisioning(run *model.Run) bool {
	return d.saveIfStatus(run, model.RunProvisioning)
}

func (d *Daemon) saveIfStatus(run *model.Run, want model.RunStatus) bool {
	d.pollMu.Lock()
	defer d.pollMu.Unlock()
	fresh, err := d.store.GetRun(run.ID)
	if err != nil || fresh.Status != want {
		return false
	}
	updated, err := d.store.UpdateRun(*run)
	if err != nil {
		return false
	}
	*run = updated
	return true
}

func (d *Daemon) saveResumed(ctx context.Context, run model.Run, loaded time.Time) (model.Run, error) {
	d.pollMu.Lock()
	fresh, err := d.store.GetRun(run.ID)
	if err == nil && fresh.Status.IsTerminal() && !fresh.UpdatedAt.Equal(loaded) {
		d.pollMu.Unlock()
		_ = d.closeRunBlock(ctx, run)
		return fresh, fmt.Errorf("run %s was %s while resuming", run.ID, fresh.Status)
	}
	delete(d.unreachableCount, run.ID)
	updated, uerr := d.store.UpdateRun(run)
	d.pollMu.Unlock()
	if uerr != nil {
		return run, uerr
	}
	return updated, nil
}

func (d *Daemon) abortCancelledProvision(ctx context.Context, run model.Run, sshTarget, repoPath, wtPath, rexHost, blockID string) bool {
	run.RexHost, run.RexBlockID = rexHost, strings.TrimSpace(blockID)
	closeErr := d.closeRunPanes(ctx, &run)
	blockOpen := closeErr != nil
	returned := true
	if wtPath = strings.TrimSpace(wtPath); wtPath != "" && !blockOpen {
		if err := d.returnLease(ctx, run, sshTarget, repoPath, wtPath, true); err != nil && !isWorktreeAlreadyReturnedErr(err) {
			returned = false
		}
	}
	d.pollMu.Lock()
	fresh, err := d.store.GetRun(run.ID)
	if err == nil {
		changed := blockOpen
		if blockOpen {
			fresh.RexHost, fresh.RexSessionID, fresh.RexBlockID = rexHost, run.RexSessionID, run.RexBlockID
			fresh.PendingCleanup = fresh.PendingCleanup || d.canDeferOfflineClose(run, closeErr)
		}
		switch {
		case wtPath != "" && (blockOpen || !returned):
			fresh.WorktreePath = wtPath
			if !fresh.PendingWorktreeCleanup && !strings.Contains(fresh.StatusMsg, "worktree kept") {
				fresh.StatusMsg += "; worktree kept (could not return it)"
			}
			changed = true
		case !blockOpen && fresh.WorktreePath != "":
			fresh.WorktreePath = ""
			changed = true
		}
		if changed {
			if saved, uerr := d.store.UpdateRun(fresh); uerr == nil {
				fresh = saved
			}
		}
	}
	d.pollMu.Unlock()
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "provision",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "provision.cancelled",
		Details:   map[string]any{"worktree_path": wtPath, "worktree_returned": returned && !blockOpen, "block_id": blockID, "block_left_open": blockOpen},
	})
	if err == nil {
		d.broadcastEvent("run.updated", &fresh)
	}
	return false
}

func (d *Daemon) CloseRun(ctx context.Context, id string, force bool) (ipc.CloseRunResult, error) {
	return d.CloseRunWithOptions(ctx, ipc.CloseRunParams{ID: id, Force: force})
}

func (d *Daemon) closeNonProvisioningRun(ctx context.Context, run model.Run, force bool, saveProgress bool) (ipc.CloseRunResult, error) {
	var (
		state    delivery.State
		stateErr error
		hasState bool
		wtPath   = strings.TrimSpace(run.WorktreePath)
	)

	if !run.Status.IsTerminal() {
		state, stateErr = d.checkDelivery(ctx, run)
		hasState = true
	}

	if !force && !saveProgress && run.Status == model.RunDisconnected {
		return ipc.CloseRunResult{
			Run:        run,
			NeedsForce: true,
			KeepReason: offlineKeepReason,
		}, nil
	}

	if !force && !saveProgress && wtPath != "" {
		deliveredHead := ""
		if hasState && stateErr == nil && state.Delivered() {
			deliveredHead = state.PRHeadOID
		}
		if reason := d.verifyWorktreeClean(ctx, run, deliveredHead); reason != "" {
			return ipc.CloseRunResult{
				Run:        run,
				NeedsForce: true,
				KeepReason: reason,
			}, nil
		}
	}

	run, claimed, _, claimedAt, err := d.claimUnlaunchedRun(run.ID, "closed by user", model.RunQueued)
	if err != nil {
		return ipc.CloseRunResult{Run: run}, err
	}
	if saveProgress {
		if verr := d.validateSaveProgressClose(run); verr != nil {
			return ipc.CloseRunResult{Run: run}, verr
		}
	} else if run.Status == model.RunProvisioning {
		return d.closeProvisioningRun(ctx, run.ID, force)
	}
	preClaim := run
	d.clearCleanupRetry(run.ID)
	wasTerminal := run.Status.IsTerminal()
	wasActive := run.Status.IsActive()
	closedBlock := strings.TrimSpace(run.RexBlockID) != ""
	deferredCleanup := false
	if err := d.closeRunPanes(ctx, &run); err != nil {
		if force && d.canDeferOfflineClose(run, err) {
			deferredCleanup = true
			closedBlock = false
		} else {
			if claimed {
				run = d.rollbackClaimedRun(preClaim, claimedAt, false)
			}
			return ipc.CloseRunResult{Run: run}, err
		}
	}

	returnedPath := strings.TrimSpace(run.WorktreePath)
	savedBranch := ""
	if saveProgress && !deferredCleanup && returnedPath != "" {
		var serr error
		savedBranch, serr = d.snapshotBeforeClose(ctx, run, returnedPath)
		if serr != nil {
			run = d.recoverCloseAfterPanesClosed(run, preClaim, claimed, claimedAt, "")
			return ipc.CloseRunResult{Run: run}, serr
		}
	}
	if !deferredCleanup && returnedPath != "" {
		if rerr := d.returnWorktreeDirect(ctx, run, returnedPath, force || saveProgress); rerr != nil {
			if force && d.canDeferOfflineClose(run, rerr) {
				deferredCleanup = true
				returnedPath = ""
			} else {
				run = d.recoverCloseAfterPanesClosed(run, preClaim, claimed, claimedAt, savedBranch)
				return ipc.CloseRunResult{Run: run, SavedBranch: savedBranch}, rerr
			}
		}
	} else if deferredCleanup {
		returnedPath = ""
	}

	d.pollMu.Lock()
	if fresh, gerr := d.store.GetRun(run.ID); gerr == nil {
		run = fresh
	}
	delete(d.unreachableCount, run.ID)
	clearDisconnectFields(&run)
	run.PendingCleanupHead = ""
	run.PRProblem = ""
	if deferredCleanup {
		run.PendingCleanup = true
		run.PendingWorktreeCleanup = true
		if closedBlock {
			run.RexBlockID = ""
			run.RexWindowID = ""
		}
	} else {
		run.PendingCleanup = false
		run.PendingWorktreeCleanup = false
		run.RexBlockID = ""
		run.RexWindowID = ""
		run.ReviewBlockID = ""
		if returnedPath != "" {
			run.WorktreePath = ""
		}
		if savedBranch != "" {
			run.SavedBranch = savedBranch
		}
	}
	now := time.Now().UTC()
	evType := "closed"
	switch {
	case wasTerminal:
		if returnedPath != "" && (run.StatusMsg == "" || !strings.Contains(run.StatusMsg, "cleaned up")) {
			run.StatusMsg = "worktree cleaned up"
		}
	case hasState && stateErr == nil && state.Delivered():
		run = applyPR(run, state)
		d.closeDispatchIssues(run, state)
		run.Status = model.RunFinished
		run.StatusMsg = "delivered: " + state.Summary()
		run.ErrorMsg = ""
		run.FinishedAt = &now
		evType = "delivered"
	default:
		if hasState {
			run = applyPR(run, state)
		}
		run.Status = model.RunCancelled
		run.StatusMsg = "closed by user"
		run.ErrorMsg = ""
		run.FinishedAt = &now
	}
	if deferredCleanup {
		run.StatusMsg = offlineClosedPendingMsg
	} else if savedBranch != "" {
		appendSavedBranchMsg(&run, savedBranch)
	}

	updated, uerr := d.store.UpdateRun(run)
	d.pollMu.Unlock()
	if uerr != nil {
		return ipc.CloseRunResult{Run: run, SavedBranch: savedBranch}, uerr
	}
	run = updated

	_, _ = d.store.SyncRunArtifacts(run)
	if returnedPath != "" {
		_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
			Timestamp: now,
			RunID:     run.ID,
			Type:      "cleanup",
			Status:    run.Status,
			Message:   "returned worktree " + returnedPath,
			Source:    "user",
		})
	}
	if !wasTerminal {
		_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
			Timestamp: now,
			RunID:     run.ID,
			Type:      evType,
			Status:    run.Status,
			Message:   run.StatusMsg,
			Source:    "user",
		})
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "daemon",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "run.closed",
		Details: map[string]any{
			"force":        force,
			"was_active":   wasActive,
			"was_terminal": wasTerminal,
			"closed_block": closedBlock,
			"returned_wt":  returnedPath,
			"final_status": string(run.Status),
		},
	})
	d.broadcastEvent("run.updated", &run)
	d.TriggerTick()
	return ipc.CloseRunResult{Run: run, SavedBranch: savedBranch}, nil
}
