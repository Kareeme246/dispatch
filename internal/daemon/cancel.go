package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (d *Daemon) CancelRun(ctx context.Context, id string) (model.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runID := strings.TrimSpace(id)
	releaseOp, opErr := d.beginRunOp(ctx, runID, "cancelling")
	if opErr != nil {
		return model.Run{}, opErr
	}
	defer releaseOp()
	stored, err := d.store.GetRun(runID)
	if err != nil {
		return model.Run{}, err
	}
	if err := mayTouch(stored); err != nil {
		if stored.IsMirror() || stored.Status.IsTerminal() {
			return stored, err
		}
		return d.cancelUnmanaged(stored)
	}
	run, claimed, provisioning, claimedAt, err := d.claimUnlaunchedRun(runID, "cancelled", model.RunQueued, model.RunProvisioning)
	if err != nil {
		return model.Run{}, err
	}
	if run.Status == model.RunCancelled || run.Status == model.RunFinished {
		return run, nil
	}
	if run.Status.IsTerminal() {
		return run, fmt.Errorf("run %s is already %s", run.ID, run.Status)
	}

	wasActive := run.Status.IsActive()
	preClaim := run
	if err := d.closeRunPanes(ctx, &run); err != nil {
		if claimed {
			run = d.rollbackClaimedRun(preClaim, claimedAt, false)
		}
		return run, err
	}

	now := time.Now().UTC()
	d.pollMu.Lock()
	updated, err := d.store.GetRun(runID)
	if err == nil {
		if updated.RexBlockID == run.RexBlockID {
			updated.RexBlockID = ""
			updated.RexWindowID = ""
		}
		updated.ReviewBlockID = run.ReviewBlockID
		if !claimed {
			clearDisconnectFields(&updated)
			updated.Status = model.RunCancelled
			updated.StatusMsg = "cancelled"
			updated.FinishedAt = &now
		}
		updated, err = d.store.UpdateRun(updated)
	}
	d.pollMu.Unlock()
	if err != nil {
		return model.Run{}, err
	}
	run = updated

	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "cancelled",
		Status:    model.RunCancelled,
		Message:   "run cancelled",
		Source:    "daemon",
	})

	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "daemon",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "run.cancelled",
		Details: map[string]any{
			"was_active": wasActive,
			"rex_host":   run.RexHost,
			"block_id":   run.RexBlockID,
		},
	})

	d.broadcastEvent("run.updated", &run)
	if wasActive {
		d.TriggerTick()
	}
	if provisioning {
		return run, nil
	}
	err = d.leaveSandbox(ctx, &run)
	return run, err
}

func (d *Daemon) CleanupRun(ctx context.Context, id string) (model.Run, error) {
	return d.CleanupRunWithOptions(ctx, ipc.CleanupRunParams{ID: id})
}

func (d *Daemon) ReprioritizeRun(ctx context.Context, id string, priority model.Priority) (model.Run, error) {
	if !model.ValidPriority(priority) {
		return model.Run{}, fmt.Errorf("invalid priority %q", priority)
	}
	runID := strings.TrimSpace(id)
	release, err := d.beginOwnedOp(ctx, runID, "changing priority")
	if err != nil {
		return model.Run{}, err
	}
	defer release()
	run, err := d.store.GetRun(runID)
	if err != nil {
		return model.Run{}, err
	}
	if run.Status != model.RunQueued {
		return run, fmt.Errorf("cannot reprioritize run %s in status %s", run.ID, run.Status)
	}

	oldPriority := run.Priority
	run.Priority = priority

	updated, err := d.store.UpdateRun(run)
	if err != nil {
		return model.Run{}, err
	}
	run = updated

	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: time.Now().UTC(),
		RunID:     run.ID,
		Type:      "reprioritized",
		Status:    run.Status,
		Message:   fmt.Sprintf("priority changed from %s to %s", oldPriority, priority),
		Source:    "daemon",
	})

	d.broadcastEvent("run.updated", &run)
	d.TriggerTick()
	return run, nil
}
