package daemon

import (
	"context"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

func (d *Daemon) verifyWorktreeClean(ctx context.Context, run model.Run, deliveredHead string) string {
	if !run.HasWorkspace() {
		return ""
	}
	status, err := d.inspectWorkspace(ctx, run, deliveredHead)
	if err != nil {
		return worktree.UninspectableReason
	}
	if !status.SafeToReturn() {
		return status.KeepReason()
	}
	return ""
}

func (d *Daemon) inspectWorkspace(ctx context.Context, run model.Run, deliveredHead string) (worktree.Status, error) {
	ws, err := d.workspaceOf(run)
	if err != nil {
		return worktree.Status{}, err
	}
	return ws.inspect(ctx, deliveredHead)
}

func (d *Daemon) returnWorktreeDirect(ctx context.Context, run model.Run, force bool) error {
	start := time.Now()
	ws, err := d.workspaceOf(run)
	if err == nil {
		err = ws.giveBack(ctx, force)
	}
	entry := debuglog.Entry{
		Level:      "info",
		Component:  run.WorkspaceKind(),
		RunID:      run.ID,
		Host:       d.runHost(run),
		Action:     run.WorkspaceKind() + ".return",
		DurationMS: time.Since(start).Milliseconds(),
		Details:    map[string]any{run.WorkspaceKind(): run.WorkspaceLabel()},
	}
	if err != nil {
		entry.Level, entry.Error = "error", err.Error()
	}
	d.logger.LogRun(run.RunDir, entry)
	return err
}

func (d *Daemon) returnLease(ctx context.Context, run model.Run, repoPath, wtPath string, force bool) error {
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
		return d.worktree.ReturnForce(ctx, repoPath, wtPath)
	}
	return d.worktree.Return(ctx, repoPath, wtPath)
}

func (d *Daemon) runHost(run model.Run) string {
	host := strings.TrimSpace(run.AssignedHost)
	if host == "" {
		return "local"
	}
	return host
}
