package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (d *Daemon) normalizeDelivery(req *model.DispatchRequest) error {
	req.DeliveryMethod = strings.TrimSpace(req.DeliveryMethod)
	if !req.Task.Delivers() {
		req.ReviewMethod, req.MergePolicy = "", ""
		if req.DeliveryMethod == "" {
			req.DeliveryMethod = req.DesignHook
		}
		return nil
	}
	if req.MergePolicy != "" {
		policy, ok := model.ParseMergePolicy(string(req.MergePolicy))
		if !ok {
			return fmt.Errorf("invalid merge policy %q (valid: yolo, human)", req.MergePolicy)
		}
		req.MergePolicy = policy
	}
	chosen := d.cfg.RequestDelivery(*req)
	req.ReviewMethod, req.MergePolicy = chosen.Review, chosen.Merge
	req.DeliveryMethod = chosen.LegacyMethod()
	return nil
}

func (d *Daemon) handleReleaseRPC(ctx context.Context, req ipc.Request) ipc.Response {
	var params ipc.ReleaseRunParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return errResponse(fmt.Errorf("invalid run.release params: %w", err))
	}
	res, err := d.ReleaseRun(ctx, params)
	if err != nil {
		return errResponse(err)
	}
	res.Run = d.shown(res.Run)
	return okResponse(res)
}

func releasable(run model.Run) error {
	switch {
	case run.Status.IsTerminal():
		return fmt.Errorf("run %s is already %s", run.ID, run.Status)
	case run.Status == model.RunQueued:
		return fmt.Errorf("cannot release queued run %s (not started yet); close it instead", run.ID)
	case run.Status == model.RunProvisioning:
		return errStillProvisioning(run)
	case !run.Task.Delivers():
		return fmt.Errorf("run %s is a %s run and opens no pull request to track", run.ID, run.Task)
	default:
		return nil
	}
}

func (d *Daemon) ReleaseRun(ctx context.Context, params ipc.ReleaseRunParams) (ipc.CloseRunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runID := strings.TrimSpace(params.ID)
	releaseOp, opErr := d.beginOwnedOp(ctx, runID, "releasing its agent")
	if opErr != nil {
		return ipc.CloseRunResult{}, opErr
	}
	defer releaseOp()

	run, err := d.store.GetRun(runID)
	if err != nil {
		return ipc.CloseRunResult{}, err
	}
	if err := releasable(run); err != nil {
		return ipc.CloseRunResult{Run: run}, err
	}
	if run.Status == model.RunAwaitingMerge && !hasPaneIDs(run) {
		return ipc.CloseRunResult{Run: run}, nil
	}
	state, err := d.checkDelivery(ctx, run)
	if err != nil && state.PRNumber == 0 {
		return ipc.CloseRunResult{Run: run}, fmt.Errorf("could not check the pull request of run %s: %w", run.ID, err)
	}
	if state.PRState == delivery.PRMerged {
		done := d.wrapUpDelivered(ctx, run, state, "delivered: "+state.Summary(), "user")
		return ipc.CloseRunResult{Run: done}, nil
	}
	if state.PRState != delivery.PROpen {
		return ipc.CloseRunResult{Run: run}, fmt.Errorf("run %s has no open pull request to track; suspend or close it instead", run.ID)
	}
	if !params.Force {
		if reason := d.releaseBlocker(ctx, run, state); reason != "" {
			return ipc.CloseRunResult{Run: run, NeedsForce: true, KeepReason: reason}, nil
		}
	}

	if err := d.closeRunPanes(ctx, &run); err != nil {
		return ipc.CloseRunResult{Run: run}, err
	}
	released, err := d.commitReleased(run, state)
	if err != nil {
		return ipc.CloseRunResult{Run: run}, err
	}
	d.captureSessionID(ctx, &released)
	d.announceReleased(released)
	err = d.stopSandboxInto(ctx, &released)
	return ipc.CloseRunResult{Run: released}, err
}

func (d *Daemon) releaseBlocker(ctx context.Context, run model.Run, state delivery.State) string {
	if run.Status == model.RunDisconnected {
		return offlineKeepReason
	}
	return d.verifyWorktreeClean(ctx, run, state.PRHeadOID)
}

func (d *Daemon) commitReleased(run model.Run, state delivery.State) (model.Run, error) {
	d.pollMu.Lock()
	defer d.pollMu.Unlock()
	reviewBlockID := run.ReviewBlockID
	run, err := d.store.GetRun(run.ID)
	if err != nil {
		return run, err
	}
	delete(d.unreachableCount, run.ID)
	clearRecoveryFields(&run)
	run = applyPR(run, state)
	run.Status = model.RunAwaitingMerge
	run.StatusMsg = awaitingMergeMsg(run)
	run.ErrorMsg = ""
	run.FinishedAt = nil
	run.ReviewBlockID = reviewBlockID
	run.RexBlockID = ""
	run.RexWindowID = ""
	return d.store.UpdateRun(run)
}

func (d *Daemon) announceReleased(run model.Run) {
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: time.Now().UTC(),
		RunID:     run.ID,
		Type:      "released",
		Status:    run.Status,
		Message:   fmt.Sprintf("agent closed; tracking PR #%d until it merges", run.PRNumber),
		Source:    "user",
	})
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "daemon",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "run.released",
		Details:   map[string]any{"pr_number": run.PRNumber, "workspace": run.WorkspaceLabel()},
	})
	d.broadcastEvent("run.updated", &run)
	d.TriggerTick()
	d.TriggerDeliveryCheck(run.ID)
}

func awaitingMergeMsg(run model.Run) string {
	if run.PRProblem != "" {
		return run.PRProblem
	}
	return fmt.Sprintf("PR #%d open · waiting for human review", run.PRNumber)
}

type prHealth struct {
	known   bool
	problem string
}

func (d *Daemon) probePRHealth(ctx context.Context, run model.Run, state delivery.State) prHealth {
	if run.Status != model.RunAwaitingMerge || state.PRState != delivery.PROpen {
		return prHealth{}
	}
	project, err := d.runProject(run)
	if err != nil {
		return prHealth{}
	}
	checks, err := d.delivery.InspectPRChecks(ctx, delivery.RepoArg(project), state.PRNumber)
	if err != nil || checks.State != delivery.PROpen {
		return prHealth{}
	}
	_, waiting, reason := delivery.EvaluateOpenPR(state.PRNumber, checks)
	if waiting {
		reason = ""
	}
	return prHealth{known: true, problem: reason}
}

func (d *Daemon) settleAwaitingMerge(ctx context.Context, run model.Run, state delivery.State, health prHealth) {
	switch {
	case state.PRState == delivery.PRClosed:
		d.cancelUnmerged(ctx, run, state)
	case state.Delivered():
		d.wrapUpDelivered(ctx, run, state, "delivered: "+state.Summary(), "daemon")
	default:
		d.recordAwaitingPR(run, state, health)
	}
}

func (d *Daemon) recordAwaitingPR(run model.Run, state delivery.State, health prHealth) {
	updated := applyPR(run, state)
	if health.known {
		updated.PRProblem = health.problem
	}
	if updated.PRNumber == run.PRNumber && updated.PRState == run.PRState && updated.PRProblem == run.PRProblem {
		return
	}
	updated.StatusMsg = awaitingMergeMsg(updated)
	saved, err := d.commitRun(updated)
	if err != nil {
		return
	}
	_ = d.store.AppendEvent(saved.RunDir, model.RunEvent{
		Timestamp: time.Now().UTC(),
		RunID:     saved.ID,
		Type:      "pr",
		Status:    saved.Status,
		Message:   awaitingMergeMsg(saved),
		Source:    "daemon",
	})
	d.broadcastEvent("run.updated", &saved)
}

func (d *Daemon) cancelUnmerged(ctx context.Context, run model.Run, state delivery.State) {
	closeErr := d.closeRunPanes(ctx, &run)
	run = applyPR(run, state)
	msg := fmt.Sprintf("PR #%d closed without merging", state.PRNumber) + d.returnDeliveredWorktree(ctx, &run, closeErr, state.PRHeadOID)
	now := time.Now().UTC()
	run.Status = model.RunCancelled
	run.StatusMsg = msg
	run.PRProblem = ""
	run.ErrorMsg = ""
	run.FinishedAt = &now
	saved, err := d.commitRun(run)
	if err != nil {
		return
	}
	_ = d.store.AppendEvent(saved.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     saved.ID,
		Type:      "cancelled",
		Status:    saved.Status,
		Message:   msg,
		Source:    "daemon",
	})
	_, _ = d.store.SyncRunArtifacts(saved)
	d.broadcastEvent("run.updated", &saved)
}

func (d *Daemon) returnDeliveredWorktree(ctx context.Context, run *model.Run, closeErr error, head string) string {
	kept := "agent terminal could not be closed"
	if closeErr == nil {
		kept, _ = d.tryReturnWorktree(ctx, run, head)
	}
	if kept == "" || !run.HasWorkspace() && run.Status == model.RunAwaitingMerge {
		return ""
	}
	return "; " + run.WorkspaceKept() + " (" + kept + ")"
}

func buildReviewFollowUpPrompt(run model.Run) string {
	return fmt.Sprintf("Your previous dispatch session was closed while PR #%d waited for human review, and has been resumed in the same preserved %s so you can follow up on it.\n\n"+
		"Read the pull request's review comments and CI checks with the `gh-axi` skill, and run `git status` and `git log -n 5` to see what is already there. Address the feedback on the same branch, push, and get every CI check passing. If there is no new feedback, say so and wait for the user. Follow the merge policy in the Dispatch system contract.\n", run.PRNumber, run.WorkspaceKind())
}
