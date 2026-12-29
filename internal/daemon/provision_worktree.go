package daemon

import (
	"context"
	"fmt"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

func (d *Daemon) acquireRunWorktree(ctx context.Context, run model.Run, project model.Project, sshTarget string, repoPath string, branch string) (worktree.LeaseResult, error) {
	logEntry := func(action string, start time.Time, err error, details map[string]any) {
		entry := debuglog.Entry{
			Level:      "info",
			Component:  "worktree",
			RunID:      run.ID,
			Host:       run.AssignedHost,
			Action:     action,
			DurationMS: time.Since(start).Milliseconds(),
			Details:    details,
		}
		if err != nil {
			entry.Level = "error"
			entry.Error = err.Error()
		}
		d.logger.LogRun(run.RunDir, entry)
	}

	repoStart := time.Now()
	var cloned bool
	var err error
	if sshTarget == "" {
		cloned, err = d.worktree.EnsureRepo(ctx, repoPath, project.RemoteURL)
	} else {
		cloned, err = d.worktree.EnsureRemoteRepo(ctx, run.AssignedHost, sshTarget, repoPath, project.RemoteURL)
	}
	if err != nil || cloned {
		logEntry("worktree.ensure_repo", repoStart, err, map[string]any{
			"repo_path":  repoPath,
			"remote_url": project.RemoteURL,
			"host":       run.AssignedHost,
			"ssh_target": sshTarget,
			"cloned":     cloned,
		})
	}
	if err != nil {
		return worktree.LeaseResult{}, fmt.Errorf("prepare repo: %w", err)
	}

	wtStart := time.Now()
	lease, err := d.worktree.Acquire(ctx, run.AssignedHost, sshTarget, repoPath, branch, "dispatch:"+run.ID)
	if err != nil {
		logEntry("worktree.acquire", wtStart, err, map[string]any{
			"repo_path":  repoPath,
			"host":       run.AssignedHost,
			"ssh_target": sshTarget,
			"branch":     branch,
		})
		return worktree.LeaseResult{}, fmt.Errorf("acquire worktree: %w", err)
	}
	if lease.Branch == "" {
		lease.Branch = branch
	}
	logEntry("worktree.acquire", wtStart, nil, map[string]any{
		"repo_path":     repoPath,
		"host":          run.AssignedHost,
		"ssh_target":    sshTarget,
		"branch":        lease.Branch,
		"worktree_path": lease.Path,
	})
	return lease, nil
}
