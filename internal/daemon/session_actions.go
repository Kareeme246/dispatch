package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

const selfCloseGraceDelay = 250 * time.Millisecond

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
	if fresh, err := d.store.GetRun(run.ID); err == nil && fresh.Status != want {
		return false
	}
	if updated, err := d.store.UpdateRun(*run); err == nil {
		*run = updated
	}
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

func (d *Daemon) FinishRun(ctx context.Context, params ipc.FinishRunParams) (ipc.FinishRunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runID := strings.TrimSpace(params.ID)
	releaseOp, opErr := d.beginRunOp(ctx, runID, "finishing")
	if opErr != nil {
		return ipc.FinishRunResult{}, opErr
	}
	defer releaseOp()

	run, err := d.store.GetRun(runID)
	if err != nil {
		return ipc.FinishRunResult{}, err
	}
	if run.Status.IsTerminal() {
		return terminalFinishResult(run)
	}
	if run.Status == model.RunProvisioning {
		return ipc.FinishRunResult{Run: run}, errStillProvisioning(run)
	}
	if run.Status == model.RunQueued {
		return ipc.FinishRunResult{Run: run}, fmt.Errorf("cannot finish queued run %s (not started yet); close it instead", run.ID)
	}

	var state delivery.State
	if run.Task == model.TaskDesign {
		_, _ = d.store.SyncRunArtifacts(run)
		if !params.Force {
			if reason := d.verifyWorktreeClean(ctx, run, ""); reason != "" {
				return ipc.FinishRunResult{
					Run:    run,
					Closed: false,
					Reason: finishWorktreeReason(reason),
				}, nil
			}
		}
	} else {
		project, perr := d.store.GetProject(run.Project)
		var stateErr error
		if perr == nil {
			state, stateErr = d.checkDelivery(ctx, run)
		} else {
			stateErr = perr
		}
		if !params.Force {
			if stateErr != nil && !errors.Is(stateErr, delivery.ErrUnsupported) {
				return ipc.FinishRunResult{
					Run:     run,
					Closed:  false,
					Waiting: true,
					Reason:  fmt.Sprintf("could not check delivery: %v", stateErr),
				}, nil
			}
			if !state.Delivered() {
				if state.PRNumber != 0 {
					d.recordPR(run, state)
					if reloaded, rerr := d.store.GetRun(run.ID); rerr == nil {
						run = reloaded
					}
				}
				res, mergedNow := d.evaluateOpenDelivery(ctx, run, project, state)
				if !mergedNow {
					return res, nil
				}
				state.PRState = delivery.PRMerged
			}
			if reason := d.verifyWorktreeClean(ctx, run, state.PRHeadOID); reason != "" {
				return ipc.FinishRunResult{
					Run:      run,
					Closed:   false,
					Reason:   finishWorktreeReason(reason),
					PRNumber: state.PRNumber,
					PRURL:    state.PRURL,
					PRState:  state.PRState,
				}, nil
			}
		}
	}

	msg := strings.TrimSpace(params.Message)
	switch {
	case msg != "":
	case state.Delivered():
		msg = "delivered: " + state.Summary()
	case run.Task == model.TaskDesign:
		msg = "design finished"
	default:
		msg = "finished by agent"
	}

	callerBlock := strings.TrimSpace(params.CallerBlock)
	if fresh, gerr := d.store.GetRun(run.ID); gerr == nil {
		run = fresh
	}
	if run.Status.IsTerminal() {
		return terminalFinishResult(run)
	}
	blockID := strings.TrimSpace(run.RexBlockID)
	selfClose := callerBlock != "" && callerBlock == blockID && !params.SkipBlockClose

	run = applyPR(run, state)
	now := time.Now().UTC()
	run.Status = model.RunFinished
	run.StatusMsg = msg
	run.ErrorMsg = ""
	run.FinishedAt = &now

	if !selfClose {
		if !params.SkipBlockClose {
			if err := d.closeRunBlock(ctx, run); err != nil {
				return ipc.FinishRunResult{Run: run}, err
			}
		}
		run.RexBlockID = ""
		run.RexWindowID = ""
		if err := d.closeReviewBlock(ctx, &run); err != nil {
			d.keepWorktreeForOpenPane(&run, "review", err)
		} else {
			d.returnFinishedWorktree(ctx, &run, state.PRHeadOID, params.Force)
		}
	}

	d.pollMu.Lock()
	delete(d.unreachableCount, run.ID)
	updated, uerr := d.store.UpdateRun(run)
	d.pollMu.Unlock()
	if uerr != nil {
		return ipc.FinishRunResult{Run: run}, uerr
	}
	run = updated
	d.closeDispatchIssues(run, state)

	_, _ = d.store.SyncRunArtifacts(run)
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "delivered",
		Status:    model.RunFinished,
		Message:   run.StatusMsg,
		Source:    "agent",
	})
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "daemon",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "run.finished",
		Details: map[string]any{
			"force":      params.Force,
			"self_close": selfClose,
			"pr_number":  run.PRNumber,
			"pr_state":   run.PRState,
		},
	})
	d.broadcastEvent("run.updated", &run)

	if selfClose {
		go d.finishSelfCloseCleanup(run.ID, blockID, state.PRHeadOID, params.Force)
	} else {
		d.TriggerTick()
	}

	return ipc.FinishRunResult{
		Run:      run,
		Closed:   true,
		Reason:   run.StatusMsg,
		PRNumber: run.PRNumber,
		PRURL:    run.PRURL,
		PRState:  run.PRState,
	}, nil
}

func (d *Daemon) evaluateOpenDelivery(ctx context.Context, run model.Run, project model.Project, state delivery.State) (ipc.FinishRunResult, bool) {
	res := ipc.FinishRunResult{
		Run:      run,
		Closed:   false,
		PRNumber: state.PRNumber,
		PRURL:    state.PRURL,
		PRState:  state.PRState,
	}
	switch {
	case state.PRState == delivery.PROpen && state.PRNumber > 0:
		checks, cerr := d.delivery.InspectPRChecks(ctx, delivery.RepoArg(project), state.PRNumber)
		if cerr != nil {
			res.Waiting = true
			res.Reason = fmt.Sprintf("PR #%d is open (could not inspect CI checks: %v)", state.PRNumber, cerr)
			return res, false
		}
		res.ChecksInfo = checks.Summary()
		merged, waiting, reason := delivery.EvaluateOpenPR(state.PRNumber, checks)
		res.Waiting, res.Reason = waiting, reason
		return res, merged
	case state.PRState == delivery.PRClosed:
		res.Reason = fmt.Sprintf("PR #%d was closed without merging", state.PRNumber)
		return res, false
	default:
		res.Reason = fmt.Sprintf("no merged PR found for branch %s and issue is still open", run.Branch)
		return res, false
	}
}

func terminalFinishResult(run model.Run) (ipc.FinishRunResult, error) {
	if run.Status != model.RunFinished {
		return ipc.FinishRunResult{Run: run}, fmt.Errorf("run %s is already %s", run.ID, run.Status)
	}
	return ipc.FinishRunResult{
		Run:      run,
		Closed:   true,
		Reason:   "already finished",
		PRNumber: run.PRNumber,
		PRURL:    run.PRURL,
		PRState:  run.PRState,
	}, nil
}

func finishWorktreeReason(reason string) string {
	if reason == worktree.UninspectableReason {
		return reason + "; retry or pass --force"
	}
	return worktree.DescribeKeepReason(reason) + "; commit or push before finishing"
}

func (d *Daemon) returnFinishedWorktree(ctx context.Context, run *model.Run, deliveredHead string, force bool) {
	wt := strings.TrimSpace(run.WorktreePath)
	if wt == "" {
		return
	}
	kept := ""
	if force {
		if err := d.returnWorktreeDirect(ctx, *run, wt, true); err != nil {
			kept = "could not return it"
		} else {
			run.WorktreePath = ""
		}
	} else {
		kept = d.returnWorktreeIfSafe(ctx, run, deliveredHead)
	}
	if kept != "" && !strings.Contains(run.StatusMsg, "worktree kept") {
		run.StatusMsg += "; worktree kept (" + kept + ")"
	}
}

func (d *Daemon) keepWorktreeForOpenPane(run *model.Run, pane string, err error) {
	run.PendingCleanup = d.canDeferOfflineClose(*run, err)
	if strings.TrimSpace(run.WorktreePath) != "" && !strings.Contains(run.StatusMsg, "worktree kept") {
		run.StatusMsg += "; worktree kept (" + pane + " terminal could not be closed)"
	}
}

func (d *Daemon) finishSelfCloseCleanup(runID, blockID, deliveredHead string, force bool) {
	select {
	case <-time.After(selfCloseGraceDelay):
	case <-d.stopCh:
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	release, err := d.beginRunOp(ctx, runID, "finishing")
	if err != nil {
		return
	}
	defer release()
	run, err := d.store.GetRun(runID)
	if err != nil || run.Status != model.RunFinished || strings.TrimSpace(run.RexBlockID) != blockID {
		return
	}
	if err := d.closeRunPanes(ctx, &run); err != nil {
		d.keepWorktreeForOpenPane(&run, "agent", err)
	} else {
		run.RexBlockID = ""
		run.RexWindowID = ""
		d.returnFinishedWorktree(ctx, &run, deliveredHead, force)
	}
	if saved, uerr := d.commitRun(run); uerr == nil {
		run = saved
	}
	d.broadcastEvent("run.updated", &run)
	d.TriggerTick()
}

func (d *Daemon) verifyWorktreeClean(ctx context.Context, run model.Run, deliveredHead string) string {
	wtPath := strings.TrimSpace(run.WorktreePath)
	if wtPath == "" {
		return ""
	}
	host := d.runHost(run)
	sshTarget, _ := d.hosts.ResolveTarget(host)
	status, err := d.worktree.Inspect(ctx, host, sshTarget, wtPath, deliveredHead)
	if err != nil {
		return worktree.UninspectableReason
	}
	if !status.SafeToReturn() {
		return status.KeepReason()
	}
	return ""
}

func (d *Daemon) returnWorktreeDirect(ctx context.Context, run model.Run, wtPath string, force bool) error {
	project, err := d.store.GetProject(run.Project)
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	host := d.runHost(run)
	sshTarget, _ := d.hosts.ResolveTarget(host)
	repoPath := worktree.ResolveRepoPath(project, host, d.cfg)
	retStart := time.Now()
	if err := d.returnLease(ctx, run, sshTarget, repoPath, wtPath, force); err != nil {
		if !isWorktreeAlreadyReturnedErr(err) {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:      "error",
				Component:  "worktree",
				RunID:      run.ID,
				Host:       host,
				Action:     "worktree.return",
				DurationMS: time.Since(retStart).Milliseconds(),
				Error:      err.Error(),
				Details:    map[string]any{"repo_path": repoPath, "ssh_target": sshTarget, "worktree_path": wtPath},
			})
			return err
		}
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:      "info",
		Component:  "worktree",
		RunID:      run.ID,
		Host:       host,
		Action:     "worktree.return",
		DurationMS: time.Since(retStart).Milliseconds(),
		Details:    map[string]any{"repo_path": repoPath, "ssh_target": sshTarget, "worktree_path": wtPath},
	})
	return nil
}

func (d *Daemon) returnLease(ctx context.Context, run model.Run, sshTarget, repoPath, wtPath string, force bool) error {
	host := d.runHost(run)
	ownerID, err := d.newerWorktreeOwner(run, host, wtPath)
	if err != nil {
		return err
	}
	if ownerID != "" {
		d.logWorktreeKept(run, host, "slot now belongs to run "+ownerID, nil)
		return nil
	}
	if force {
		return d.worktree.ReturnForce(ctx, host, sshTarget, repoPath, wtPath)
	}
	return d.worktree.Return(ctx, host, sshTarget, repoPath, wtPath)
}

func (d *Daemon) runHost(run model.Run) string {
	host := strings.TrimSpace(run.AssignedHost)
	if host == "" {
		return "local"
	}
	return host
}

func (d *Daemon) prepareFinishScript(ctx context.Context, run model.Run, sshTarget, remoteRunDir string) string {
	if strings.TrimSpace(run.RunDir) == "" {
		return ""
	}
	scriptBytes := []byte(finishScriptContent())
	localPath := filepath.Join(run.RunDir, "finish.sh")
	if err := os.WriteFile(localPath, scriptBytes, 0o755); err != nil {
		return ""
	}
	if sshTarget == "" || remoteRunDir == "" {
		return localPath
	}
	synced, err := d.worktree.SyncFileToRemote(ctx, sshTarget, remoteRunDir, "finish.sh", scriptBytes)
	if err != nil {
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:     "warn",
			Component: "provision",
			RunID:     run.ID,
			Host:      run.AssignedHost,
			Action:    "finish_script.sync",
			Error:     err.Error(),
			Details:   map[string]any{"ssh_target": sshTarget, "remote_run_dir": remoteRunDir},
		})
		return ""
	}
	return synced
}

func (d *Daemon) buildRunDispatchEnv(run model.Run, project model.Project, artifactDir, branch, finishScript string) map[string]string {
	env := map[string]string{
		"DISPATCH_RUN_ID":        run.ID,
		"DISPATCH_PROJECT":       run.Project,
		"DISPATCH_TASK":          string(run.Task),
		"DISPATCH_ARTIFACT_DIR":  artifactDir,
		"DISPATCH_DESIGN_HOOK":   run.DesignHook,
		"DISPATCH_DELIVERY_HOOK": run.DeliveryMethod,
		"DISPATCH_BRANCH":        branch,
	}
	if repo := delivery.RepoArg(project); repo != "" {
		env["DISPATCH_REPO"] = repo
	}
	if refs := run.IssueRefs(); len(refs) > 0 {
		env["DISPATCH_ISSUES"] = strings.Join(refs, ",")
	}
	if strings.TrimSpace(finishScript) != "" {
		env["DISPATCH_FINISH_SCRIPT"] = finishScript
	}
	if run.SplitReviewBlock {
		env["DISPATCH_SPLIT_REVIEW_BLOCK"] = "1"
	}
	if strings.TrimSpace(run.HarnessSessionID) != "" {
		env["DISPATCH_HARNESS_SESSION_ID"] = strings.TrimSpace(run.HarnessSessionID)
	}
	return env
}

func (d *Daemon) buildResumeDispatchEnv(ctx context.Context, run model.Run, artifactDir string) map[string]string {
	project, _ := d.store.GetProject(run.Project)
	sshTarget, _ := d.hosts.ResolveTarget(d.runHost(run))
	remoteRunDir := ""
	if sshTarget != "" {
		remoteRunDir = "~/.dispatch/runs/" + sanitizeSlug(run.Project) + "/" + run.ID
	}
	finishScript := d.prepareFinishScript(ctx, run, sshTarget, remoteRunDir)
	return d.buildRunDispatchEnv(run, project, artifactDir, run.Branch, finishScript)
}

func finishScriptContent() string {
	return `#!/bin/sh
set -eu

if command -v dispatch >/dev/null 2>&1; then
  exec dispatch run finish "$@"
fi

to_seconds() {
  case "$1" in
    *h) n="${1%h}"; mult=3600 ;;
    *m) n="${1%m}"; mult=60 ;;
    *s) n="${1%s}"; mult=1 ;;
    *) n="$1"; mult=1 ;;
  esac
  case "$n" in
    ''|*[!0-9]*) echo "finish: invalid duration: $1" >&2; exit 2 ;;
  esac
  echo $((n * mult))
}

WAIT=0
FORCE=0
TIMEOUT=900
INTERVAL=15

while [ $# -gt 0 ]; do
  case "$1" in
    --wait) WAIT=1 ;;
    --force) FORCE=1 ;;
    --timeout=*) TIMEOUT="$(to_seconds "${1#*=}")" ;;
    --timeout) shift; TIMEOUT="$(to_seconds "${1:-}")" ;;
    --interval=*) INTERVAL="$(to_seconds "${1#*=}")" ;;
    --interval) shift; INTERVAL="$(to_seconds "${1:-}")" ;;
    --message=*|-m=*) ;;
    --message|-m) shift ;;
  esac
  [ $# -gt 0 ] && shift
done

close_block() {
  if [ -n "${REX_BLOCK:-}" ] && command -v rex >/dev/null 2>&1; then
    (sleep 0.2; rex block close "$REX_BLOCK") >/dev/null 2>&1 &
  fi
}

if [ "$FORCE" -eq 1 ]; then
  close_block
  echo "finish: forced close requested"
  exit 0
fi

if [ -n "$(git status --porcelain 2>/dev/null || true)" ]; then
  echo "finish: worktree has uncommitted changes; commit or push before finishing" >&2
  exit 1
fi

BRANCH="${DISPATCH_BRANCH:-$(git rev-parse --abbrev-ref HEAD 2>/dev/null || true)}"
if [ -z "$BRANCH" ] || [ "$BRANCH" = "HEAD" ]; then
  echo "finish: could not determine git branch" >&2
  exit 1
fi

if ! command -v gh >/dev/null 2>&1; then
  echo "finish: gh (GitHub CLI) is not installed or not on PATH; install and authenticate it, or pass --force" >&2
  exit 1
fi
GH_ERR="$(mktemp)"
trap 'rm -f "$GH_ERR"' EXIT
gh_error() {
  tr '\n' ' ' < "$GH_ERR" | sed 's/ *$//'
}

set --
if [ -n "${DISPATCH_REPO:-}" ]; then
  set -- -R "$DISPATCH_REPO"
fi

PR_QUERY='[.[] | {n: .number, s: .state, o: .headRefOid, r: ({"MERGED": 3, "OPEN": 2, "CLOSED": 1}[.state] // 0)}] | sort_by([.r, .n]) | last // empty | "\(.n) \(.s) \(.o)"'
CHECKS_QUERY='[.statusCheckRollup[]? | if (.status // "") != "" then (if .status != "COMPLETED" then "pending" elif (.conclusion == "SUCCESS" or .conclusion == "NEUTRAL" or .conclusion == "SKIPPED") then "passed" elif (.conclusion // "") == "" then "pending" else "failed" end) else (if .state == "SUCCESS" then "passed" elif (.state == "FAILURE" or .state == "ERROR") then "failed" else "pending" end) end] as $c | "\(.state) \(.mergeStateStatus // "UNKNOWN") \($c | length) \($c | map(select(. == "failed")) | length) \($c | map(select(. == "pending")) | length)"'

head_delivered() {
  if [ -n "$1" ] && git merge-base --is-ancestor HEAD "$1" 2>/dev/null; then
    return 0
  fi
  [ "$(git rev-list --count HEAD --not --remotes 2>/dev/null || echo 1)" = "0" ]
}

DEADLINE=$(( $(date +%s) + TIMEOUT ))
while :; do
  if PR="$(gh pr list "$@" --head "$BRANCH" --state all --limit 10 --json number,state,headRefOid --jq "$PR_QUERY" 2>"$GH_ERR")"; then
    LOOKUP=ok
  else
    LOOKUP=failed
    PR=""
  fi
  NUM="$(printf '%s' "$PR" | cut -d' ' -f1)"
  STATE="$(printf '%s' "$PR" | cut -d' ' -f2)"
  OID="$(printf '%s' "$PR" | cut -d' ' -f3)"
  REASON=""
  if [ "$LOOKUP" = failed ]; then
    STATE=LOOKUP_FAILED
    REASON="could not check delivery (gh pr list failed for branch $BRANCH: $(gh_error))"
  fi
  case "$STATE" in
    MERGED|LOOKUP_FAILED) ;;
    OPEN)
      CHECKS="$(gh pr view "$NUM" "$@" --json state,mergeStateStatus,statusCheckRollup --jq "$CHECKS_QUERY" 2>"$GH_ERR" || true)"
      if [ -z "$CHECKS" ]; then
        REASON="PR #$NUM is open (could not inspect CI checks: $(gh_error))"
      else
        VIEW_STATE="$(printf '%s' "$CHECKS" | cut -d' ' -f1)"
        MERGE_STATE="$(printf '%s' "$CHECKS" | cut -d' ' -f2)"
        TOTAL="$(printf '%s' "$CHECKS" | cut -d' ' -f3)"
        FAILED="$(printf '%s' "$CHECKS" | cut -d' ' -f4)"
        PENDING="$(printf '%s' "$CHECKS" | cut -d' ' -f5)"
        if [ "$VIEW_STATE" = "MERGED" ]; then
          STATE=MERGED
        elif [ "$VIEW_STATE" = "CLOSED" ]; then
          echo "finish: PR #$NUM was closed without merging" >&2
          exit 1
        elif [ "$FAILED" -gt 0 ]; then
          echo "finish: PR #$NUM has failing CI checks" >&2
          exit 1
        elif [ "$MERGE_STATE" = "DIRTY" ]; then
          echo "finish: PR #$NUM has merge conflicts" >&2
          exit 1
        elif [ "$PENDING" -gt 0 ]; then
          REASON="PR #$NUM is open; CI checks still running"
        elif [ "$TOTAL" -eq 0 ]; then
          REASON="PR #$NUM is open; no checks reported yet"
        else
          REASON="PR #$NUM checks passed; waiting for it to merge"
        fi
      fi
      ;;
    CLOSED)
      echo "finish: PR #$NUM was closed without merging" >&2
      exit 1
      ;;
    *)
      echo "finish: no merged PR found for branch $BRANCH" >&2
      exit 1
      ;;
  esac

  if [ "$STATE" = "MERGED" ]; then
    if ! head_delivered "$OID"; then
      echo "finish: worktree has unpushed commits not in merged PR #$NUM; push them before finishing" >&2
      exit 1
    fi
    close_block
    echo "finish: verified merged PR #$NUM for $BRANCH; closing session"
    exit 0
  fi

  if [ "$WAIT" -eq 1 ] && [ "$(date +%s)" -lt "$DEADLINE" ]; then
    sleep "$INTERVAL"
    continue
  fi
  if [ "$WAIT" -eq 1 ]; then
    echo "finish: timed out waiting: $REASON" >&2
  else
    echo "finish: $REASON" >&2
  fi
  exit 1
done
`
}
