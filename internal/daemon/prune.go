package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

const (
	DefaultPruneOlderThan = 7 * 24 * time.Hour
	minOrphanPruneGrace   = time.Minute
)

func ParsePruneDuration(raw string) (time.Duration, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultPruneOlderThan, "7d", nil
	}
	if trimmed == "0" {
		return 0, "0s", nil
	}
	if strings.HasSuffix(strings.ToLower(trimmed), "d") {
		numStr := strings.TrimSpace(trimmed[:len(trimmed)-1])
		days, err := strconv.ParseFloat(numStr, 64)
		if err != nil || days < 0 {
			return 0, "", fmt.Errorf("invalid --older-than duration %q (examples: 7d, 24h, 30m)", raw)
		}
		return time.Duration(days * float64(24*time.Hour)), trimmed, nil
	}
	dur, err := time.ParseDuration(trimmed)
	if err != nil || dur < 0 {
		return 0, "", fmt.Errorf("invalid --older-than duration %q (examples: 7d, 24h, 30m)", raw)
	}
	return dur, trimmed, nil
}

func (d *Daemon) handlePruneRPC(ctx context.Context, req ipc.Request) ipc.Response {
	var params ipc.PruneParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid storage.prune params: %w", err))
		}
	}
	res, err := d.pruneEverywhere(ctx, params)
	if err != nil {
		return errResponse(err)
	}
	return okResponse(res)
}

func prunable(status model.RunStatus) bool {
	return status.IsTerminal() || status == model.RunParked
}

func runPruneRefTime(r model.Run) time.Time {
	if r.FinishedAt != nil && !r.FinishedAt.IsZero() {
		return r.FinishedAt.UTC()
	}
	if !r.UpdatedAt.IsZero() {
		return r.UpdatedAt.UTC()
	}
	return r.CreatedAt.UTC()
}

func (d *Daemon) Prune(ctx context.Context, params ipc.PruneParams) (ipc.PruneResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		olderThan time.Duration
		ageLabel  string
		err       error
	)
	if params.All {
		olderThan = 0
		ageLabel = "all"
	} else {
		olderThan, ageLabel, err = ParsePruneDuration(params.OlderThan)
		if err != nil {
			return ipc.PruneResult{}, err
		}
	}

	projectFilter := strings.TrimSpace(params.Project)
	hostFilter := strings.TrimSpace(params.Host)
	now := d.now()

	res := ipc.PruneResult{
		DryRun:    !params.Apply,
		OlderThan: ageLabel,
		Runs:      make([]ipc.PrunedRunItem, 0),
	}

	runs, err := d.store.ListRuns(store.RunFilter{Owned: true, MasterID: params.MasterID})
	if err != nil {
		return res, fmt.Errorf("list runs: %w", err)
	}

	failedRunDirs := make(map[string]struct{})
	prunedCount := 0

	for _, run := range runs {
		if projectFilter != "" && !strings.EqualFold(strings.TrimSpace(run.Project), projectFilter) {
			continue
		}
		host := d.runHost(run)
		if hostFilter != "" && !strings.EqualFold(host, hostFilter) {
			continue
		}
		if !prunable(run.Status) {
			continue
		}
		if run.Status == model.RunParked && !params.IncludeParked {
			continue
		}
		if !params.All && now.Sub(runPruneRefTime(run)) < olderThan {
			continue
		}
		if err := mayTouch(run); err != nil {
			res.Skipped = append(res.Skipped, ipc.PruneSkippedItem{
				ID:      run.ID,
				Project: run.Project,
				Status:  run.Status,
				Host:    host,
				Reason:  err.Error(),
			})
			continue
		}

		item, skipped := d.pruneSingleRun(ctx, run, params, &res.Warnings, failedRunDirs)
		if skipped != nil {
			res.Skipped = append(res.Skipped, *skipped)
			continue
		}
		if item == nil {
			continue
		}
		res.Runs = append(res.Runs, *item)
		res.ReclaimedBytes += item.LocalBytes
		prunedCount++
	}

	if hostFilter == "" || strings.EqualFold(hostFilter, "local") {
		minAge := minOrphanPruneGrace
		if !params.All && olderThan > minAge {
			minAge = olderThan
		}
		orphans, oerr := d.store.ListOrphanRunDirs(projectFilter, minAge, now)
		if oerr != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("scan orphan run dirs: %v", oerr))
		} else {
			for _, orphan := range orphans {
				if _, failed := failedRunDirs[filepath.Clean(orphan.Path)]; failed {
					continue
				}
				bytes := orphan.Bytes
				if params.Apply {
					removedBytes, rerr := d.store.RemoveRunDir(orphan.Path)
					if rerr != nil {
						res.Warnings = append(res.Warnings, fmt.Sprintf("remove orphan dir %s: %v", orphan.Path, rerr))
						continue
					}
					bytes = removedBytes
				}
				res.OrphanDirs = append(res.OrphanDirs, ipc.PrunedDirItem{
					Path:    orphan.Path,
					Project: orphan.Project,
					RunID:   orphan.RunID,
					Bytes:   bytes,
				})
				res.ReclaimedBytes += bytes
			}
		}
	}

	if projectFilter == "" && (hostFilter == "" || strings.EqualFold(hostFilter, "local")) {
		d.pruneOrphanSandboxes(ctx, params.Apply, &res)
	}

	if !params.SkipPools && projectFilter == "" && (hostFilter == "" || strings.EqualFold(hostFilter, "local")) {
		res.Pools = []worktree.PoolPruneResult{d.worktree.PrunePool(ctx, params.Apply, params.PruneOrphans)}
	}

	if !params.SkipLogs && projectFilter == "" && (hostFilter == "" || strings.EqualFold(hostFilter, "local")) {
		logRes := d.pruneDaemonLog(params.Apply)
		res.DaemonLog = logRes
		res.ReclaimedBytes += logRes.ReclaimedBytes
	}

	if params.Apply {
		poolsRemoved := 0
		for _, p := range res.Pools {
			poolsRemoved += p.Removed
		}
		if prunedCount > 0 || len(res.OrphanDirs) > 0 || res.DaemonLog.ReclaimedBytes > 0 || poolsRemoved > 0 {
			d.logger.Log(debuglog.Entry{
				Level:     "info",
				Component: "storage",
				Action:    "storage.prune",
				Details: map[string]any{
					"runs_pruned":     prunedCount,
					"orphan_dirs":     len(res.OrphanDirs),
					"pools_removed":   poolsRemoved,
					"skipped":         len(res.Skipped),
					"reclaimed_bytes": res.ReclaimedBytes,
				},
			})
		}
		if prunedCount > 0 {
			d.broadcastEvent("runs.pruned", nil)
		}
	}

	return res, nil
}

func hasPaneIDs(run model.Run) bool {
	return strings.TrimSpace(run.RexBlockID) != "" ||
		strings.TrimSpace(run.RexWindowID) != "" ||
		strings.TrimSpace(run.ReviewBlockID) != ""
}

func clearPaneIDs(run *model.Run) {
	run.RexBlockID = ""
	run.RexWindowID = ""
	run.ReviewBlockID = ""
}

func shouldClosePrunePanes(run model.Run, includeParkedOrphan bool) bool {
	if strings.TrimSpace(run.RexBlockID) != "" || strings.TrimSpace(run.ReviewBlockID) != "" {
		return true
	}
	return includeParkedOrphan && run.Status == model.RunParked && strings.TrimSpace(run.RexSessionID) != ""
}

func (d *Daemon) pruneSingleRun(ctx context.Context, run model.Run, params ipc.PruneParams, warnings *[]string, failedRunDirs map[string]struct{}) (*ipc.PrunedRunItem, *ipc.PruneSkippedItem) {
	host := d.runHost(run)
	dirtyRun := false
	persistPartial := func() {
		if !params.Apply || !dirtyRun {
			return
		}
		if updated, uerr := d.commitRun(run); uerr == nil {
			run = updated
			d.broadcastEvent("run.updated", &run)
		}
	}
	skip := func(reason string) (*ipc.PrunedRunItem, *ipc.PruneSkippedItem) {
		persistPartial()
		return nil, &ipc.PruneSkippedItem{
			ID:      run.ID,
			Project: run.Project,
			Status:  run.Status,
			Host:    host,
			Reason:  reason,
		}
	}

	var releaseOp func()
	if params.Apply {
		var opErr error
		releaseOp, opErr = d.beginRunOp(ctx, run.ID, "pruning")
		if opErr != nil {
			return skip(opErr.Error())
		}
		defer releaseOp()

		d.pollMu.Lock()
		fresh, gerr := d.store.GetRun(run.ID)
		d.pollMu.Unlock()
		if gerr != nil {
			return nil, nil
		}
		run = fresh
		host = d.runHost(run)
		if !prunable(run.Status) {
			return nil, nil
		}
		if run.Status == model.RunParked && !params.IncludeParked {
			return nil, nil
		}
		if err := mayTouch(run); err != nil {
			return skip(err.Error())
		}
	}

	item := &ipc.PrunedRunItem{
		ID:           run.ID,
		Project:      run.Project,
		Status:       run.Status,
		Host:         host,
		WorktreePath: run.WorkspaceLabel(),
		LocalBytes:   store.DirSize(run.RunDir),
	}

	if run.HasWorkspace() {
		ws, werr := d.workspaceOf(run)
		if werr != nil {
			return skip(werr.Error())
		}
		ownerID, oerr := ws.reassignedTo()
		if oerr != nil {
			return skip(oerr.Error())
		}
		if ownerID != "" {
			item.WorktreeNote = "slot reassigned to " + ownerID
			if params.Apply && shouldClosePrunePanes(run, false) {
				hadPaneIDs := hasPaneIDs(run)
				if cerr := d.closeRunPanes(ctx, &run); cerr != nil {
					return skip("close open pane: " + cerr.Error())
				}
				clearPaneIDs(&run)
				if hadPaneIDs {
					dirtyRun = true
				}
			}
		} else {
			needsSnapshot := false
			forceReturn := params.Force
			if !params.Force || params.SaveProgress {
				look := ws.inspect
				if !params.Apply {
					look = func(ctx context.Context, _ string) (worktree.Status, error) { return ws.lastKnown(ctx) }
				}
				status, ierr := look(ctx, "")
				if ierr != nil {
					return skip("could not inspect " + run.WorkspaceKind() + ": " + ierr.Error())
				}
				if !status.SafeToReturn() {
					if run.Sandboxed() {
						return skip(worktree.DescribeKeepReason(run.WorkspaceKind(), status.KeepReason()) + " (look with dispatch run shell, or use --force)")
					}
					if !params.SaveProgress {
						return skip(worktree.DescribeKeepReason(run.WorkspaceKind(), status.KeepReason()) + " (use --save-progress or --force)")
					}
					needsSnapshot = true
					forceReturn = true
				}
			}
			if params.Apply && shouldClosePrunePanes(run, true) {
				hadPaneIDs := hasPaneIDs(run)
				if cerr := d.closeRunPanes(ctx, &run); cerr != nil {
					return skip("close open pane: " + cerr.Error())
				}
				clearPaneIDs(&run)
				if hadPaneIDs {
					dirtyRun = true
				}
			}
			if needsSnapshot {
				if !params.Apply {
					item.SavedBranch = worktree.SavedBranchName(run.Branch, run.ID)
				} else {
					snap, serr := d.saveWorktreeProgress(ctx, run)
					if serr != nil {
						return skip("save progress branch: " + serr.Error())
					}
					if snap.Existed {
						item.SavedBranch = snap.Branch
						run.SavedBranch = snap.Branch
						appendSavedBranchMsg(&run, snap.Branch)
						dirtyRun = true
					}
				}
			}
			if params.Apply {
				if rerr := d.returnWorktreeDirect(ctx, run, forceReturn || run.Sandboxed()); rerr != nil {
					return skip("return " + run.WorkspaceKind() + ": " + rerr.Error())
				}
				run.DropWorkspace()
				dirtyRun = true
			}
			item.WorktreeReturned = true
		}
	} else if params.Apply && shouldClosePrunePanes(run, false) {
		hadPaneIDs := hasPaneIDs(run)
		if cerr := d.closeRunPanes(ctx, &run); cerr != nil {
			return skip("close open pane: " + cerr.Error())
		}
		clearPaneIDs(&run)
		if hadPaneIDs {
			dirtyRun = true
		}
	}

	if params.Apply {
		d.forgetPrunedRunState(run.ID)
		if derr := d.store.DeleteRuns([]string{run.ID}); derr != nil {
			return skip("delete run record: " + derr.Error())
		}
		if removedBytes, rerr := d.store.RemoveRunDir(run.RunDir); rerr != nil {
			item.LocalBytes = 0
			if cleanDir := filepath.Clean(strings.TrimSpace(run.RunDir)); cleanDir != "" && failedRunDirs != nil {
				failedRunDirs[cleanDir] = struct{}{}
			}
			if warnings != nil {
				*warnings = append(*warnings, fmt.Sprintf("remove run dir %s: %v", run.RunDir, rerr))
			}
		} else {
			item.LocalBytes = removedBytes
		}
	}

	return item, nil
}

func (d *Daemon) forgetPrunedRunState(runID string) {
	d.pollMu.Lock()
	delete(d.unreachableCount, runID)
	d.pollMu.Unlock()
	d.sandboxes.forget(runID)
	if d.recovery != nil {
		d.recovery.mu.Lock()
		delete(d.recovery.sessionProbeAt, runID)
		delete(d.recovery.lastSeenAt, runID)
		d.recovery.mu.Unlock()
	}
}

func (d *Daemon) pruneDaemonLog(apply bool) ipc.PruneLogResult {
	logPath := ""
	if d.logger != nil {
		logPath = strings.TrimSpace(d.logger.Path())
	}
	if logPath == "" && d.cfg != nil {
		logPath = debuglog.DaemonLogPath(d.cfg.BaseDir)
	}
	if logPath == "" {
		return ipc.PruneLogResult{}
	}

	const keepBytes = debuglog.DefaultPruneKeepBytes
	var (
		before    int64
		after     int64
		reclaimed int64
		err       error
	)
	if apply {
		if d.logger != nil && d.logger.Path() == logPath {
			before, after, reclaimed, err = d.logger.TrimDaemonLog(keepBytes)
		} else {
			before, after, reclaimed, err = debuglog.TrimFile(logPath, keepBytes)
		}
	} else {
		before, after, reclaimed, err = debuglog.EstimateTrimReclaim(logPath, keepBytes)
	}
	res := ipc.PruneLogResult{
		Path:           logPath,
		BeforeBytes:    before,
		AfterBytes:     after,
		ReclaimedBytes: reclaimed,
		Applied:        apply,
	}
	if err != nil {
		res.Error = err.Error()
	}
	return res
}

func (d *Daemon) saveWorktreeProgress(ctx context.Context, run model.Run) (worktree.SnapshotResult, error) {
	wtPath := strings.TrimSpace(run.WorktreePath)
	host := d.runHost(run)
	branchName := worktree.SavedBranchName(run.Branch, run.ID)
	msg := fmt.Sprintf("dispatch: saved worktree snapshot for %s (%s)", run.ID, strings.TrimSpace(run.Branch))
	start := time.Now()
	snap, err := d.worktree.SnapshotBranch(ctx, wtPath, branchName, msg)
	if err != nil {
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:      "error",
			Component:  "worktree",
			RunID:      run.ID,
			Host:       host,
			Action:     "worktree.snapshot",
			DurationMS: time.Since(start).Milliseconds(),
			Error:      err.Error(),
			Details:    map[string]any{"worktree_path": wtPath, "branch": branchName},
		})
		return worktree.SnapshotResult{}, err
	}
	if snap.Existed {
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:      "info",
			Component:  "worktree",
			RunID:      run.ID,
			Host:       host,
			Action:     "worktree.snapshot",
			DurationMS: time.Since(start).Milliseconds(),
			Details: map[string]any{
				"worktree_path": wtPath,
				"saved_branch":  snap.Branch,
				"commit":        snap.Commit,
				"dirty":         snap.Dirty,
			},
		})
		_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
			Timestamp: d.now(),
			RunID:     run.ID,
			Type:      "worktree_saved",
			Status:    run.Status,
			Message:   "saved worktree progress to branch " + snap.Branch,
			Source:    "daemon",
		})
	}
	return snap, nil
}

func (d *Daemon) validateSaveProgressClose(run model.Run) error {
	if run.Status == model.RunProvisioning {
		return fmt.Errorf("cannot save worktree progress while run %s is still provisioning", run.ID)
	}
	if err := refuseInSandbox(run, saveProgressRefusal); err != nil {
		return err
	}
	if run.Status == model.RunDisconnected {
		return fmt.Errorf("cannot save worktree progress for run %s while Rex is not answering", run.ID)
	}
	return nil
}

func (d *Daemon) snapshotBeforeClose(ctx context.Context, run model.Run) (string, error) {
	ownerID, oerr := d.newerWorktreeOwner(run, d.runHost(run), run.WorktreePath)
	if oerr != nil {
		return "", oerr
	}
	if ownerID != "" {
		return "", nil
	}
	snap, serr := d.saveWorktreeProgress(ctx, run)
	if serr != nil {
		return "", serr
	}
	if snap.Existed {
		return snap.Branch, nil
	}
	return "", nil
}

func (d *Daemon) recoverCloseAfterPanesClosed(run, preClaim model.Run, claimed bool, claimedAt time.Time, savedBranch string) model.Run {
	if claimed {
		if savedBranch != "" {
			preClaim.SavedBranch = savedBranch
		}
		return d.rollbackClaimedRun(preClaim, claimedAt, true)
	}
	d.pollMu.Lock()
	fresh, err := d.store.GetRun(run.ID)
	if err != nil {
		d.pollMu.Unlock()
		return run
	}
	changed := fresh.RexBlockID != "" || fresh.RexWindowID != "" || fresh.ReviewBlockID != ""
	fresh.RexBlockID = ""
	fresh.RexWindowID = ""
	fresh.ReviewBlockID = ""
	if savedBranch != "" && fresh.SavedBranch != savedBranch {
		fresh.SavedBranch = savedBranch
		changed = true
	}
	wasActive := fresh.Status.IsActive()
	if wasActive {
		delete(d.unreachableCount, fresh.ID)
		clearDisconnectFields(&fresh)
		fresh.Status = model.RunParked
		fresh.StopReason = model.StopReasonUserSuspend
		fresh.StatusMsg = "agent stopped · " + fresh.WorkspaceKept()
		fresh.ErrorMsg = ""
		fresh.FinishedAt = nil
		changed = true
	}
	if !changed {
		d.pollMu.Unlock()
		return fresh
	}
	updated, uerr := d.store.UpdateRun(fresh)
	d.pollMu.Unlock()
	if uerr != nil {
		return fresh
	}
	d.broadcastEvent("run.updated", &updated)
	if wasActive {
		d.TriggerTick()
	}
	return updated
}

func appendSavedBranchMsg(run *model.Run, savedBranch string) {
	if savedBranch == "" || strings.Contains(run.StatusMsg, savedBranch) {
		return
	}
	if run.StatusMsg == "" {
		run.StatusMsg = "saved to " + savedBranch
		return
	}
	run.StatusMsg += " · saved to " + savedBranch
}

func (d *Daemon) CloseRunWithOptions(ctx context.Context, params ipc.CloseRunParams) (ipc.CloseRunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runID := strings.TrimSpace(params.ID)
	releaseOp, opErr := d.beginOwnedOp(ctx, runID, "closing")
	if opErr != nil {
		return ipc.CloseRunResult{}, opErr
	}
	defer releaseOp()

	run, err := d.store.GetRun(runID)
	if err != nil {
		return ipc.CloseRunResult{}, err
	}
	if params.SaveProgress {
		if verr := d.validateSaveProgressClose(run); verr != nil {
			return ipc.CloseRunResult{Run: run}, verr
		}
		return d.closeNonProvisioningRun(ctx, run, false, true)
	}
	if run.Status == model.RunProvisioning {
		return d.closeProvisioningRun(ctx, run.ID, params.Force)
	}
	return d.closeNonProvisioningRun(ctx, run, params.Force, false)
}

func (d *Daemon) CleanupRunWithOptions(ctx context.Context, params ipc.CleanupRunParams) (model.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runID := strings.TrimSpace(params.ID)
	releaseOp, opErr := d.beginOwnedOp(ctx, runID, "cleaning up")
	if opErr != nil {
		return model.Run{}, opErr
	}
	defer releaseOp()

	run, err := d.store.GetRun(runID)
	if err != nil {
		return model.Run{}, err
	}
	if !run.HasWorkspace() {
		return run, nil
	}
	if run.Status.IsActive() || run.Status == model.RunQueued {
		return run, fmt.Errorf("cannot clean up run %s while it is %s; suspend or close it first", run.ID, run.Status)
	}

	if run.Status == model.RunAwaitingMerge {
		return run, fmt.Errorf("run %s is awaiting merge and keeps its %s; close it to stop tracking its PR and return the %s", run.ID, run.WorkspaceKind(), run.WorkspaceKind())
	}

	dirtyRun := false
	persistPartial := func() {
		if !dirtyRun {
			return
		}
		if updated, uerr := d.commitRun(run); uerr == nil {
			run = updated
			d.broadcastEvent("run.updated", &run)
		}
	}

	hadPaneIDs := hasPaneIDs(run)
	if err := d.closeRunPanes(ctx, &run); err != nil {
		return run, err
	}
	clearPaneIDs(&run)
	if hadPaneIDs {
		dirtyRun = true
	}

	savedBranch := ""
	if params.SaveProgress {
		if err := refuseInSandbox(run, saveProgressRefusal); err != nil {
			return run, err
		}
		ownerID, oerr := d.newerWorktreeOwner(run, d.runHost(run), run.WorktreePath)
		if oerr != nil {
			persistPartial()
			return run, oerr
		}
		if ownerID == "" {
			snap, serr := d.saveWorktreeProgress(ctx, run)
			if serr != nil {
				persistPartial()
				return run, serr
			}
			if snap.Existed {
				savedBranch = snap.Branch
				run.SavedBranch = savedBranch
				appendSavedBranchMsg(&run, savedBranch)
				dirtyRun = true
			}
		}
	}

	if err := d.returnWorktreeDirect(ctx, run, params.SaveProgress); err != nil {
		persistPartial()
		return run, err
	}

	returned := returnedMsg(run)
	run.DropWorkspace()
	if savedBranch != "" {
		run.SavedBranch = savedBranch
	}
	if run.Status == model.RunParked {
		d.retireParkedRun(ctx, &run)
	} else if run.StatusMsg == "" || !strings.Contains(run.StatusMsg, "cleaned up") {
		run.StatusMsg = run.WorkspaceKind() + " cleaned up"
	}
	appendSavedBranchMsg(&run, savedBranch)

	updated, err := d.commitRun(run)
	if err != nil {
		return run, err
	}
	run = updated

	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: d.now(),
		RunID:     run.ID,
		Type:      "cleanup",
		Status:    run.Status,
		Message:   returned,
		Source:    "daemon",
	})
	d.broadcastEvent("run.updated", &run)
	return run, nil
}
