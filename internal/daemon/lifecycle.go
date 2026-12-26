package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

const deliveryCheckInterval = 45 * time.Second

func (d *Daemon) TriggerDeliveryCheck(runID string) {
	select {
	case d.deliveryCh <- runID:
	default:
	}
}

func (d *Daemon) deliveryLoop(ctx context.Context) {
	_ = d.SweepDelivery(ctx)
	ticker := time.NewTicker(deliveryCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = d.SweepDelivery(ctx)
		case runID := <-d.deliveryCh:
			if run, err := d.store.GetRun(runID); err == nil {
				d.checkDeliveryFor(ctx, run)
			}
		}
	}
}

func awaitsDelivery(s model.RunStatus) bool {
	switch s {
	case model.RunWorking, model.RunBlocked, model.RunIdle, model.RunParked, model.RunAwaitingMerge:
		return true
	default:
		return false
	}
}

func (d *Daemon) SweepDelivery(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runs, err := d.store.ListRuns(store.RunFilter{})
	if err != nil {
		return err
	}
	for _, candidate := range runs {
		d.checkDeliveryFor(ctx, candidate)
	}
	return nil
}

func (d *Daemon) checkDeliveryFor(ctx context.Context, candidate model.Run) {
	if !awaitsDelivery(candidate.Status) {
		return
	}
	state, cerr := d.checkDelivery(ctx, candidate)
	if cerr != nil && state.PRNumber == 0 {
		return
	}
	health := d.probePRHealth(ctx, candidate, state)
	release, ok := d.tryBackgroundRunOp(candidate.ID)
	if !ok {
		return
	}
	defer release()
	run, gerr := d.store.GetRun(candidate.ID)
	if gerr != nil || !awaitsDelivery(run.Status) {
		return
	}
	if run.Status == model.RunAwaitingMerge {
		d.settleAwaitingMerge(ctx, run, state, health)
		return
	}
	if state.Delivered() && run.Status != model.RunWorking {
		d.wrapUpDelivered(ctx, run, state, "delivered: "+state.Summary(), "daemon")
		return
	}
	d.recordPR(run, state)
}

func (d *Daemon) checkDelivery(ctx context.Context, run model.Run) (delivery.State, error) {
	project, err := d.store.GetProject(run.Project)
	if err != nil {
		return delivery.State{}, err
	}
	state, err := d.delivery.Check(ctx, project, run)
	if err != nil && !errors.Is(err, delivery.ErrUnsupported) {
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:     "warn",
			Component: "lifecycle",
			RunID:     run.ID,
			Host:      run.AssignedHost,
			Action:    "delivery.check",
			Error:     err.Error(),
			Details:   map[string]any{"branch": run.Branch, "issue_id": run.IssueID},
		})
	}
	return state, err
}

func applyPR(run model.Run, state delivery.State) model.Run {
	if state.PRNumber != 0 {
		run.PRNumber = state.PRNumber
		run.PRURL = state.PRURL
		run.PRState = state.PRState
	}
	return run
}

func (d *Daemon) recordPR(run model.Run, state delivery.State) {
	updated := applyPR(run, state)
	if updated.PRNumber == run.PRNumber && updated.PRState == run.PRState {
		return
	}
	saved, err := d.commitRun(updated)
	if err != nil {
		return
	}
	_ = d.store.AppendEvent(saved.RunDir, model.RunEvent{
		Timestamp: time.Now().UTC(),
		RunID:     saved.ID,
		Type:      "pr",
		Status:    saved.Status,
		Message:   state.Summary(),
		Source:    "daemon",
	})
	d.broadcastEvent("run.updated", &saved)
}

func (d *Daemon) wrapUpDelivered(ctx context.Context, run model.Run, state delivery.State, msg, source string) model.Run {
	closeErr := d.closeRunPanes(ctx, &run)
	closedBlock := closeErr == nil && strings.TrimSpace(run.RexBlockID) != ""
	run.PendingCleanup = d.canDeferOfflineClose(run, closeErr)

	run = applyPR(run, state)
	d.closeDispatchIssues(run, state)
	msg += d.returnDeliveredWorktree(ctx, &run, closeErr, state.PRHeadOID)
	run.PRProblem = ""
	now := time.Now().UTC()
	run.Status = model.RunFinished
	run.StatusMsg = msg
	run.ErrorMsg = ""
	run.FinishedAt = &now
	if saved, err := d.commitRun(run); err == nil {
		run = saved
	}
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "delivered",
		Status:    model.RunFinished,
		Message:   msg,
		Source:    source,
	})
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "lifecycle",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "lifecycle.delivered",
		Details: map[string]any{
			"pr_number":     run.PRNumber,
			"pr_state":      run.PRState,
			"issue_closed":  state.IssueClosed,
			"closed_block":  closedBlock,
			"worktree_kept": run.WorktreePath,
		},
	})
	_, _ = d.store.SyncRunArtifacts(run)
	d.broadcastEvent("run.updated", &run)
	d.TriggerTick()
	return run
}

func (d *Daemon) returnWorktreeIfSafe(ctx context.Context, run *model.Run, deliveredHead string) string {
	kept, _ := d.tryReturnWorktree(ctx, run, deliveredHead)
	return kept
}

func (d *Daemon) tryReturnWorktree(ctx context.Context, run *model.Run, deliveredHead string) (string, error) {
	wtPath := strings.TrimSpace(run.WorktreePath)
	if wtPath == "" {
		return "", nil
	}
	host := strings.TrimSpace(run.AssignedHost)
	if host == "" {
		host = "local"
	}
	sshTarget, _ := d.hosts.ResolveTarget(host)
	status, err := d.worktree.Inspect(ctx, host, sshTarget, wtPath, deliveredHead)
	if err != nil {
		d.logWorktreeKept(*run, host, "inspect failed", err)
		return "could not inspect it", err
	}
	if !status.SafeToReturn() {
		d.logWorktreeKept(*run, host, status.KeepReason(), nil)
		return status.KeepReason(), nil
	}
	if status.Exists {
		project, perr := d.store.GetProject(run.Project)
		if perr != nil {
			d.logWorktreeKept(*run, host, "project lookup failed", perr)
			return "could not return it", perr
		}
		repoPath := worktree.ResolveRepoPath(project, host, d.cfg)
		if rerr := d.returnLease(ctx, *run, sshTarget, repoPath, wtPath, false); rerr != nil && !isWorktreeAlreadyReturnedErr(rerr) {
			d.logWorktreeKept(*run, host, "return failed", rerr)
			return "could not return it", rerr
		}
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "worktree",
		RunID:     run.ID,
		Host:      host,
		Action:    "worktree.return",
		Details:   map[string]any{"worktree_path": wtPath, "existed": status.Exists, "reason": "delivered"},
	})
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: time.Now().UTC(),
		RunID:     run.ID,
		Type:      "cleanup",
		Status:    run.Status,
		Message:   "returned worktree " + wtPath,
		Source:    "daemon",
	})
	run.WorktreePath = ""
	return "", nil
}

func (d *Daemon) logWorktreeKept(run model.Run, host, reason string, err error) {
	entry := debuglog.Entry{
		Level:     "info",
		Component: "worktree",
		RunID:     run.ID,
		Host:      host,
		Action:    "worktree.kept",
		Details:   map[string]any{"worktree_path": run.WorktreePath, "reason": reason},
	}
	if err != nil {
		entry.Level = "warn"
		entry.Error = err.Error()
	}
	d.logger.LogRun(run.RunDir, entry)
}

func (d *Daemon) settleStoppedRun(ctx context.Context, run model.Run, reason string, crashed bool) model.Run {
	reviewErr := d.closeReviewBlock(ctx, &run)
	state, err := d.checkDelivery(ctx, run)
	run = applyPR(run, state)
	if err == nil && state.Delivered() {
		return d.wrapUpDelivered(ctx, run, state, "delivered: "+state.Summary(), "daemon")
	}
	now := time.Now().UTC()
	evType := "parked"
	if strings.TrimSpace(run.WorktreePath) != "" {
		run.Status = model.RunParked
		run.StatusMsg = reason + " · worktree kept"
		run.FinishedAt = nil
	} else {
		evType = "failed"
		run.PendingCleanup = d.canDeferOfflineClose(run, reviewErr)
		run.Status = model.RunFailed
		run.StatusMsg = reason
		run.FinishedAt = &now
	}
	run.ErrorMsg = ""
	if crashed {
		run.ErrorMsg = reason
	}
	if strings.TrimSpace(run.StopReason) == "" {
		if crashed {
			run.StopReason = model.StopReasonProcessCrashed
		} else {
			run.StopReason = model.StopReasonBlockVanished
		}
	}
	if saved, uerr := d.commitRun(run); uerr == nil {
		run = saved
	}
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      evType,
		Status:    run.Status,
		Message:   run.StatusMsg,
		Source:    "daemon",
	})
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "lifecycle",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "lifecycle." + evType,
		Details: map[string]any{
			"reason":        reason,
			"stop_reason":   run.StopReason,
			"rex_host":      run.RexHost,
			"block_id":      run.RexBlockID,
			"worktree_path": run.WorktreePath,
		},
	})
	d.broadcastEvent("run.updated", &run)
	return run
}

func (d *Daemon) handleStoppedStatus(ctx context.Context, run model.Run, status model.RunStatus, msg string) model.Run {
	reported := !strings.HasPrefix(strings.TrimSpace(msg), "process exited")
	if status != model.RunFinished || !reported {
		return d.settleStoppedRun(ctx, run, stopReason(status, msg), status == model.RunFailed)
	}
	state, _ := d.checkDelivery(ctx, run)
	summary := strings.TrimSpace(msg)
	switch {
	case state.Delivered():
		summary = "delivered: " + state.Summary()
	case summary == "":
		summary = "agent reported it finished"
	default:
		summary = "agent reported it finished: " + summary
	}
	run.StopReason = ""
	return d.wrapUpDelivered(ctx, run, state, summary, "osc7501")
}

const reconnectingMsg = "reconnecting to rex host..."

func (d *Daemon) noteReconnected(run model.Run, attempts int, status model.RunStatus, msg string) model.Run {
	if attempts == 0 && run.StatusMsg != reconnectingMsg {
		return run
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
			"unreachable_count": attempts,
		},
	})
	if run.StatusMsg != reconnectingMsg || strings.TrimSpace(msg) != "" || status.IsTerminal() {
		return run
	}
	run.StatusMsg = string(run.Status)
	if saved, err := d.store.UpdateRun(run); err == nil {
		run = saved
		d.broadcastEvent("run.updated", &run)
	}
	return run
}

func stopReason(status model.RunStatus, msg string) string {
	msg = strings.TrimSpace(msg)
	switch {
	case strings.HasPrefix(msg, "process exited"):
		return "agent" + strings.TrimPrefix(msg, "process")
	case msg != "":
		return "agent stopped: " + msg
	case status == model.RunFailed:
		return "agent reported a failure"
	default:
		return "agent reported it finished"
	}
}

func (d *Daemon) retireParkedRun(ctx context.Context, run *model.Run) {
	now := time.Now().UTC()
	run.FinishedAt = &now
	if state, err := d.checkDelivery(ctx, *run); err == nil && state.Delivered() {
		*run = applyPR(*run, state)
		d.closeDispatchIssues(*run, state)
		run.Status = model.RunFinished
		run.StatusMsg = "delivered: " + state.Summary()
		return
	}
	run.Status = model.RunCancelled
	run.StatusMsg = "discarded: worktree cleaned up"
}

func (d *Daemon) migrateLegacyRuns() {
	_ = os.Remove(filepath.Join(d.cfg.BaseDir, "seen_runs.json"))
	runs, err := d.store.ListRuns(store.RunFilter{Status: model.RunFailed})
	if err != nil {
		return
	}
	for _, run := range runs {
		if strings.TrimSpace(run.WorktreePath) == "" || run.PendingCleanup {
			continue
		}
		run.Status = model.RunParked
		run.FinishedAt = nil
		reason := strings.TrimSpace(run.ErrorMsg)
		if reason == "" || strings.Contains(reason, "rex block no longer exists") {
			run.ErrorMsg = ""
			reason = "Rex terminal closed"
		}
		run.StatusMsg = reason + " · worktree kept"
		if saved, uerr := d.store.UpdateRun(run); uerr == nil {
			_ = d.store.AppendEvent(saved.RunDir, model.RunEvent{
				Timestamp: time.Now().UTC(),
				RunID:     saved.ID,
				Type:      "parked",
				Status:    model.RunParked,
				Message:   "worktree preserved; run can be resumed or cleaned up",
				Source:    "daemon",
			})
		}
	}
}
