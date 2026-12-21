package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
		res, err := d.CloseRun(ctx, params.ID, params.Force)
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

	default:
		return errResponse(fmt.Errorf("unknown method %q", req.Method)), false
	}
}

func (d *Daemon) SuspendRun(ctx context.Context, id string) (model.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d.pollMu.Lock()
	run, err := d.store.GetRun(strings.TrimSpace(id))
	if err != nil {
		d.pollMu.Unlock()
		return model.Run{}, err
	}
	if run.Status == model.RunParked {
		d.pollMu.Unlock()
		return run, nil
	}
	if run.Status == model.RunQueued {
		d.pollMu.Unlock()
		return run, fmt.Errorf("cannot suspend queued run %s (no worktree to preserve); close it instead", run.ID)
	}
	if run.Status.IsTerminal() {
		d.pollMu.Unlock()
		return run, fmt.Errorf("cannot suspend run %s in terminal status %s", run.ID, run.Status)
	}
	if run.Status == model.RunProvisioning {
		d.pollMu.Unlock()
		return run, errStillProvisioning(run)
	}

	closedBlock := false
	blockID := strings.TrimSpace(run.RexBlockID)
	if blockID != "" {
		closeStart := time.Now()
		if closeErr := d.rex.CloseBlock(ctx, run.RexHost, blockID); closeErr != nil {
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
		} else {
			closedBlock = true
		}
	}

	delete(d.unreachableCount, run.ID)
	now := time.Now().UTC()
	run.RexBlockID = ""
	run.RexWindowID = ""
	run.Status = model.RunParked
	run.StatusMsg = "suspended · worktree kept"
	run.ErrorMsg = ""
	run.FinishedAt = nil

	updated, err := d.store.UpdateRun(run)
	d.pollMu.Unlock()
	if err != nil {
		return model.Run{}, err
	}
	run = updated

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
			"closed_block":  closedBlock,
			"block_id":      blockID,
			"worktree_path": run.WorktreePath,
		},
	})
	d.broadcastEvent("run.updated", &run)
	d.TriggerTick()
	return run, nil
}

func errStillProvisioning(run model.Run) error {
	return fmt.Errorf("run %s is still provisioning; wait for its agent to start, then try again", run.ID)
}

func (d *Daemon) closeProvisioningRun(ctx context.Context, id string, force bool) (ipc.CloseRunResult, error) {
	d.pollMu.Lock()
	run, err := d.store.GetRun(id)
	if err != nil {
		d.pollMu.Unlock()
		return ipc.CloseRunResult{}, err
	}
	if run.Status != model.RunProvisioning {
		d.pollMu.Unlock()
		return d.CloseRun(ctx, id, force)
	}
	if !force {
		d.pollMu.Unlock()
		return ipc.CloseRunResult{Run: run, NeedsForce: true, KeepReason: provisioningKeepReason}, nil
	}
	if blockID := strings.TrimSpace(run.RexBlockID); blockID != "" {
		_ = d.rex.CloseBlock(ctx, run.RexHost, blockID)
	}
	delete(d.unreachableCount, run.ID)
	now := time.Now().UTC()
	run.RexBlockID = ""
	run.RexWindowID = ""
	run.Status = model.RunCancelled
	run.StatusMsg = "cancelled while provisioning"
	run.ErrorMsg = ""
	run.FinishedAt = &now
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

func (d *Daemon) saveProvisioning(run *model.Run) bool {
	d.pollMu.Lock()
	defer d.pollMu.Unlock()
	if fresh, err := d.store.GetRun(run.ID); err == nil && fresh.Status != model.RunProvisioning {
		return false
	}
	if updated, err := d.store.UpdateRun(*run); err == nil {
		*run = updated
	}
	return true
}

func (d *Daemon) abortCancelledProvision(ctx context.Context, run model.Run, sshTarget, repoPath, wtPath, rexHost, blockID string) bool {
	if blockID = strings.TrimSpace(blockID); blockID != "" {
		_ = d.rex.CloseBlock(ctx, rexHost, blockID)
	}
	returned := true
	if wtPath = strings.TrimSpace(wtPath); wtPath != "" {
		if err := d.worktree.Return(ctx, run.AssignedHost, sshTarget, repoPath, wtPath); err != nil && !isWorktreeAlreadyReturnedErr(err) {
			returned = false
		}
	}
	d.pollMu.Lock()
	fresh, err := d.store.GetRun(run.ID)
	if err == nil && returned && fresh.WorktreePath != "" {
		fresh.WorktreePath = ""
		if saved, uerr := d.store.UpdateRun(fresh); uerr == nil {
			fresh = saved
		}
	}
	d.pollMu.Unlock()
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "provision",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "provision.cancelled",
		Details:   map[string]any{"worktree_path": wtPath, "worktree_returned": returned, "block_id": blockID},
	})
	if err == nil {
		d.broadcastEvent("run.updated", &fresh)
	}
	return false
}

func (d *Daemon) CloseRun(ctx context.Context, id string, force bool) (ipc.CloseRunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	run, err := d.store.GetRun(strings.TrimSpace(id))
	if err != nil {
		return ipc.CloseRunResult{}, err
	}
	if run.Status == model.RunProvisioning {
		return d.closeProvisioningRun(ctx, run.ID, force)
	}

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

	if !force && wtPath != "" {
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

	d.pollMu.Lock()
	if fresh, gerr := d.store.GetRun(run.ID); gerr == nil {
		run = fresh
	}
	if run.Status == model.RunProvisioning {
		d.pollMu.Unlock()
		return d.closeProvisioningRun(ctx, run.ID, force)
	}
	wasTerminal := run.Status.IsTerminal()
	wasActive := run.Status.IsActive()
	blockID := strings.TrimSpace(run.RexBlockID)
	closedBlock := false
	if blockID != "" {
		closeStart := time.Now()
		if closeErr := d.rex.CloseBlock(ctx, run.RexHost, blockID); closeErr != nil {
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
		} else {
			closedBlock = true
		}
	}

	returnedPath := strings.TrimSpace(run.WorktreePath)
	if returnedPath != "" {
		if rerr := d.returnWorktreeDirect(ctx, run, returnedPath); rerr != nil {
			d.pollMu.Unlock()
			return ipc.CloseRunResult{Run: run}, rerr
		}
		run.WorktreePath = ""
	}

	delete(d.unreachableCount, run.ID)
	run.RexBlockID = ""
	run.RexWindowID = ""
	now := time.Now().UTC()
	evType := "closed"
	switch {
	case wasTerminal:
		if returnedPath != "" && (run.StatusMsg == "" || !strings.Contains(run.StatusMsg, "cleaned up")) {
			run.StatusMsg = "worktree cleaned up"
		}
	case hasState && stateErr == nil && state.Delivered():
		run = applyPR(run, state)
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

	updated, uerr := d.store.UpdateRun(run)
	d.pollMu.Unlock()
	if uerr != nil {
		return ipc.CloseRunResult{Run: run}, uerr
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
	return ipc.CloseRunResult{Run: run}, nil
}

func (d *Daemon) FinishRun(ctx context.Context, params ipc.FinishRunParams) (ipc.FinishRunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	run, err := d.store.GetRun(strings.TrimSpace(params.ID))
	if err != nil {
		return ipc.FinishRunResult{}, err
	}
	if run.Status == model.RunFinished {
		return ipc.FinishRunResult{
			Run:      run,
			Closed:   true,
			Reason:   "already finished",
			PRNumber: run.PRNumber,
			PRURL:    run.PRURL,
			PRState:  run.PRState,
		}, nil
	}
	if run.Status.IsTerminal() {
		return ipc.FinishRunResult{Run: run}, fmt.Errorf("run %s is already %s", run.ID, run.Status)
	}

	var state delivery.State
	if run.Task == model.TaskDesign {
		_, _ = d.store.SyncRunArtifacts(run)
		if !params.Force {
			if reason := d.verifyWorktreeClean(ctx, run, ""); reason != "" {
				return ipc.FinishRunResult{
					Run:    run,
					Closed: false,
					Reason: fmt.Sprintf("worktree has %s; commit or push before finishing", reason),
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
					d.pollMu.Lock()
					if fresh, gerr := d.store.GetRun(run.ID); gerr == nil {
						d.recordPR(fresh, state)
						if reloaded, rerr := d.store.GetRun(run.ID); rerr == nil {
							run = reloaded
						}
					}
					d.pollMu.Unlock()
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
					Reason:   fmt.Sprintf("worktree has %s; commit or push before finishing", reason),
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
	d.pollMu.Lock()
	if fresh, gerr := d.store.GetRun(run.ID); gerr == nil {
		run = fresh
	}
	blockID := strings.TrimSpace(run.RexBlockID)
	rexHost := run.RexHost
	selfClose := callerBlock != "" && callerBlock == blockID && !params.SkipBlockClose

	run = applyPR(run, state)
	now := time.Now().UTC()
	run.Status = model.RunFinished
	run.StatusMsg = msg
	run.ErrorMsg = ""
	run.FinishedAt = &now
	delete(d.unreachableCount, run.ID)

	run.RexBlockID = ""
	run.RexWindowID = ""
	if !selfClose {
		if blockID != "" && !params.SkipBlockClose {
			_ = d.rex.CloseBlock(ctx, rexHost, blockID)
		}
		if strings.TrimSpace(run.WorktreePath) != "" {
			if params.Force {
				if rerr := d.returnWorktreeDirect(ctx, run, run.WorktreePath); rerr == nil {
					run.WorktreePath = ""
				}
			} else if kept := d.returnWorktreeIfSafe(ctx, &run, state.PRHeadOID); kept != "" {
				run.StatusMsg += "; worktree kept (" + kept + ")"
			}
		}
	}

	updated, uerr := d.store.UpdateRun(run)
	d.pollMu.Unlock()
	if uerr != nil {
		return ipc.FinishRunResult{Run: run}, uerr
	}
	run = updated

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
		go d.finishSelfCloseCleanup(run.ID, rexHost, blockID, state.PRHeadOID, params.Force)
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
		checks, cerr := d.delivery.InspectPRChecks(ctx, project, state.PRNumber)
		if cerr != nil {
			res.Waiting = true
			res.Reason = fmt.Sprintf("PR #%d is open (could not inspect CI checks: %v)", state.PRNumber, cerr)
			return res, false
		}
		res.ChecksInfo = checks.Summary()
		if checks.State == delivery.PRMerged {
			return res, true
		}
		switch {
		case checks.Failed > 0:
			res.Reason = fmt.Sprintf("PR #%d has failing CI checks: %s", state.PRNumber, strings.Join(checks.FailedNames, ", "))
		case checks.Pending > 0:
			res.Waiting = true
			res.Reason = fmt.Sprintf("PR #%d is open; CI checks still running (%s)", state.PRNumber, checks.Summary())
		case checks.IsMergeBlocked():
			res.Reason = fmt.Sprintf("PR #%d merge is blocked (%s)", state.PRNumber, strings.ToLower(checks.MergeStateStatus))
		default:
			res.Reason = fmt.Sprintf("PR #%d checks passed, but PR is not merged yet", state.PRNumber)
		}
		return res, false
	case state.PRState == delivery.PRClosed:
		res.Reason = fmt.Sprintf("PR #%d was closed without merging", state.PRNumber)
		return res, false
	default:
		res.Reason = fmt.Sprintf("no merged PR found for branch %s and issue is still open", run.Branch)
		return res, false
	}
}

func (d *Daemon) finishSelfCloseCleanup(runID, rexHost, blockID, deliveredHead string, force bool) {
	select {
	case <-time.After(selfCloseGraceDelay):
	case <-d.stopCh:
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	d.pollMu.Lock()
	run, err := d.store.GetRun(runID)
	if err != nil {
		d.pollMu.Unlock()
		return
	}
	if blockID != "" {
		_ = d.rex.CloseBlock(ctx, rexHost, blockID)
	}
	if strings.TrimSpace(run.WorktreePath) != "" {
		if force {
			if rerr := d.returnWorktreeDirect(ctx, run, run.WorktreePath); rerr == nil {
				run.WorktreePath = ""
			}
		} else if kept := d.returnWorktreeIfSafe(ctx, &run, deliveredHead); kept != "" && !strings.Contains(run.StatusMsg, "worktree kept") {
			run.StatusMsg += "; worktree kept (" + kept + ")"
		}
	}
	if saved, uerr := d.store.UpdateRun(run); uerr == nil {
		run = saved
	}
	d.pollMu.Unlock()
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
		return "could not inspect worktree"
	}
	if !status.SafeToReturn() {
		return status.KeepReason()
	}
	return ""
}

func (d *Daemon) returnWorktreeDirect(ctx context.Context, run model.Run, wtPath string) error {
	project, err := d.store.GetProject(run.Project)
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	host := d.runHost(run)
	sshTarget, _ := d.hosts.ResolveTarget(host)
	repoPath := worktree.ResolveRepoPath(project, host, d.cfg)
	retStart := time.Now()
	if err := d.worktree.Return(ctx, host, sshTarget, repoPath, wtPath); err != nil {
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
	if sshTarget != "" && remoteRunDir != "" {
		if synced, err := d.worktree.SyncFileToRemote(ctx, sshTarget, remoteRunDir, "finish.sh", scriptBytes); err == nil {
			return synced
		}
	}
	return localPath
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
	if repo := projectRepoSlug(project); repo != "" {
		env["DISPATCH_REPO"] = repo
	}
	if strings.TrimSpace(finishScript) != "" {
		env["DISPATCH_FINISH_SCRIPT"] = finishScript
	}
	return env
}

func (d *Daemon) buildResumeDispatchEnv(run model.Run, artifactDir string) map[string]string {
	project, _ := d.store.GetProject(run.Project)
	finishScript := ""
	if strings.TrimSpace(run.RunDir) != "" {
		candidate := filepath.Join(run.RunDir, "finish.sh")
		if _, err := os.Stat(candidate); err == nil {
			finishScript = candidate
		}
		if isRemoteRexHost(run.RexHost) {
			finishScript = "~/.dispatch/runs/" + sanitizeSlug(run.Project) + "/" + run.ID + "/finish.sh"
		}
	}
	return d.buildRunDispatchEnv(run, project, artifactDir, run.Branch, finishScript)
}

func projectRepoSlug(project model.Project) string {
	owner, repo := strings.TrimSpace(project.Owner), strings.TrimSpace(project.Repo)
	if owner == "" || repo == "" {
		return ""
	}
	host := strings.TrimSpace(project.GitHost)
	if host == "" || strings.EqualFold(host, "github.com") {
		return owner + "/" + repo
	}
	return host + "/" + owner + "/" + repo
}

func finishScriptContent() string {
	return `#!/bin/sh
set -eu

if command -v dispatch >/dev/null 2>&1; then
  exec dispatch run finish "$@"
fi

WAIT=0
FORCE=0
TIMEOUT=900
INTERVAL=15

while [ $# -gt 0 ]; do
  case "$1" in
    --wait) WAIT=1 ;;
    --force) FORCE=1 ;;
    --timeout) shift; TIMEOUT="${1:-900}" ;;
    --interval) shift; INTERVAL="${1:-15}" ;;
    --message|-m) shift ;;
  esac
  shift || break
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
REPO="${DISPATCH_REPO:-}"
if [ -z "$BRANCH" ]; then
  echo "finish: could not determine git branch" >&2
  exit 1
fi

REPO_ARGS=""
if [ -n "$REPO" ]; then
  REPO_ARGS="-R $REPO"
fi

ELAPSED=0
while :; do
  PR_JSON="$(gh pr list $REPO_ARGS --head "$BRANCH" --state all --limit 10 --json number,state,headRefOid 2>/dev/null || echo '[]')"
  MERGED_OID="$(printf '%s' "$PR_JSON" | tr '{}' '\n' | grep '"state":"MERGED"' | head -n1 | sed -n 's/.*"headRefOid":"\([^"]*\)".*/\1/p')"
  if [ -n "$MERGED_OID" ]; then
    if ! git merge-base --is-ancestor HEAD "$MERGED_OID" 2>/dev/null; then
      echo "finish: local HEAD has commits not in merged PR ($MERGED_OID)" >&2
      exit 1
    fi
    close_block
    echo "finish: verified merged PR for $BRANCH; closing session"
    exit 0
  fi

  OPEN_NUM="$(printf '%s' "$PR_JSON" | tr '{}' '\n' | grep '"state":"OPEN"' | head -n1 | sed -n 's/.*"number":\([0-9]*\).*/\1/p')"
  if [ -n "$OPEN_NUM" ] && [ "$WAIT" -eq 1 ] && [ "$ELAPSED" -lt "$TIMEOUT" ]; then
    sleep "$INTERVAL"
    ELAPSED=$((ELAPSED + INTERVAL))
    continue
  fi

  if [ -n "$OPEN_NUM" ]; then
    echo "finish: PR #$OPEN_NUM is still open and not merged" >&2
  else
    echo "finish: no merged PR found for branch $BRANCH" >&2
  fi
  exit 1
done
`
}
