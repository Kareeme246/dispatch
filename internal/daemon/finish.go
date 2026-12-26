package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

const selfCloseGraceDelay = 250 * time.Millisecond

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
