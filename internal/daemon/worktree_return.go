package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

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
