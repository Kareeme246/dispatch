package daemon

import (
	"context"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

func (d *Daemon) trustedHarnesses(ctx context.Context, run model.Run, worktreePath string) *harness.Registry {
	start := time.Now()
	host := d.runHost(run)
	var outcome harness.TrustOutcome
	project, err := d.store.GetProject(run.Project)
	if err == nil {
		sshTarget, _ := d.hosts.ResolveTarget(host)
		outcome, err = d.harnesses.TrustWorktree(ctx, harness.TrustTarget{
			Harness:      run.Harness,
			SSHTarget:    sshTarget,
			RepoPath:     worktree.ResolveRepoPath(project, host, d.cfg),
			WorktreePath: worktreePath,
		})
	}

	entry := debuglog.Entry{
		Level:      "info",
		Component:  "provision",
		RunID:      run.ID,
		Host:       run.AssignedHost,
		Action:     "harness.trust_worktree",
		DurationMS: time.Since(start).Milliseconds(),
		Details: map[string]any{
			"harness":       run.Harness,
			"worktree_path": worktreePath,
			"launch_args":   outcome.LaunchArgs,
			"record_path":   outcome.RecordPath,
			"recorded":      outcome.Recorded,
			"skipped":       outcome.Skipped,
		},
	}
	reason := outcome.Skipped
	if err != nil {
		reason = err.Error()
		entry.Level = "warn"
		entry.Error = reason
	}
	d.logger.LogRun(run.RunDir, entry)

	switch {
	case reason != "":
		d.recordTrustEvent(run, "trust_skipped", "launched without trusting the worktree: "+reason)
	case outcome.Recorded:
		d.recordTrustEvent(run, "trusted", "trusted "+worktreePath+" for "+run.Harness+" in "+outcome.RecordPath)
	}
	return d.harnesses.WithLaunchArgs(run.Harness, outcome.LaunchArgs)
}

func (d *Daemon) recordTrustEvent(run model.Run, eventType, message string) {
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: time.Now().UTC(),
		RunID:     run.ID,
		Type:      eventType,
		Status:    run.Status,
		Message:   message,
		Source:    "daemon",
	})
}
