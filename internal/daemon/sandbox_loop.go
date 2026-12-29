package daemon

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
	"github.com/Kareeme246/dispatch/internal/sandbox"
)

const (
	orphanSweepEvery = time.Hour
	orphanMinAge     = time.Hour
	copyRetryAfter   = 30 * time.Second
)

func (d *Daemon) tendSandboxes(ctx context.Context, outcomes []runProbeOutcome) {
	for _, out := range outcomes {
		if out.state.Status != "" && !out.state.ProcessExited && !out.state.Status.IsTerminal() {
			d.copyWhenChanged(ctx, out.runID, out.state)
		}
	}
	runs, err := d.runsHere(allRuns)
	if err != nil {
		return
	}
	for _, run := range runs {
		if run.Sandbox.Running && run.Status.IsActive() {
			d.ensureSandboxBoardBridge(run)
		}
		if run.Sandbox.Running && !run.Status.IsActive() {
			d.stopIdleSandbox(ctx, run)
		}
	}
	if d.sandboxes.sweepDue(d.now()) {
		d.sandboxes.work.Go(func() {
			defer d.sandboxes.end(orphanSweepKey)
			d.sweepSandboxes(ctx)
		})
	}
}

func (d *Daemon) stopIdleSandbox(ctx context.Context, run model.Run) {
	key := "stop " + run.ID
	if d.sandboxes.shellOpen(run.ID) || !d.sandboxes.begin(key) {
		return
	}
	release, ok := d.tryBackgroundRunOp(run.ID)
	if !ok {
		d.sandboxes.end(key)
		return
	}
	d.sandboxes.work.Go(func() {
		defer d.sandboxes.end(key)
		defer release()
		b, err := d.boxOf(run)
		if err == nil {
			err = b.locked(ctx, func() error {
				if b.run.Status.IsActive() {
					return nil
				}
				return b.stop(ctx)
			})
		}
		if err != nil {
			return
		}
		if fresh, err := d.store.GetRun(run.ID); err == nil {
			d.broadcastEvent("run.updated", &fresh)
		}
	})
}

func (d *Daemon) copyWhenChanged(ctx context.Context, runID string, state rex.BlockState) {
	run, err := d.store.GetRun(runID)
	if err != nil || !run.Sandbox.Running || !run.Status.IsActive() {
		return
	}
	seen := string(state.Status) + "|" + state.RequestID
	key := "copy " + runID
	d.sandboxes.mu.Lock()
	last := d.sandboxes.copied[runID]
	d.sandboxes.mu.Unlock()
	settled := last.seen == seen && (last.retryAt.IsZero() || d.now().Before(last.retryAt))
	if settled || !d.sandboxes.begin(key) {
		return
	}
	d.sandboxes.work.Go(func() {
		defer d.sandboxes.end(key)
		mark := copyMark{seen: seen}
		err := d.copyFromSandbox(ctx, run, state)
		if err != nil {
			mark.retryAt = d.now().Add(copyRetryAfter)
		}
		d.sandboxes.mu.Lock()
		d.sandboxes.copied[runID] = mark
		d.sandboxes.mu.Unlock()
		if err == nil {
			d.TriggerPoll()
		}
	})
}

func (d *Daemon) copyFromSandbox(ctx context.Context, run model.Run, state rex.BlockState) error {
	b, err := d.boxOf(run)
	if err != nil {
		return err
	}
	return b.locked(ctx, func() error {
		if !b.run.Sandbox.Running || !b.run.Sandbox.Launched {
			return nil
		}
		copyErr := b.copyBack(ctx)
		if state.Status == model.RunIdle && run.Task == model.TaskDesignImplement {
			status, err := b.check(ctx, "")
			if err != nil {
				return errors.Join(copyErr, err)
			}
			d.actions.probeMu.Lock()
			d.actions.probes[probeKey{runID: run.ID, name: "gate"}] = probeResult{
				requestID: state.RequestID, value: status.Exists && !status.Dirty && status.Unpushed == 0,
			}
			d.actions.probeMu.Unlock()
		}
		return copyErr
	})
}

const orphanSweepKey = "sweep"

func (s *sandboxState) sweepDue(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy[orphanSweepKey] || !s.sweptAt.IsZero() && now.Sub(s.sweptAt) < orphanSweepEvery {
		return false
	}
	s.busy[orphanSweepKey] = true
	s.sweptAt = now
	return true
}

func (d *Daemon) sweepSandboxes(ctx context.Context) {
	runs, err := d.runsHere(allRuns)
	if err != nil {
		return
	}
	for _, run := range runs {
		if run.Sandbox.Discard {
			d.finishDiscard(ctx, run)
		}
	}
	orphans, problems := d.orphanSandboxes(ctx)
	for _, orphan := range orphans {
		if err := orphan.remove(ctx); err != nil {
			problems = append(problems, orphan.name+": "+err.Error())
			continue
		}
		d.logger.Log(debuglog.Entry{Level: "info", Component: "sandbox", Action: "sandbox.orphan_removed", Details: map[string]any{"sandbox": orphan.name}})
	}
	if len(problems) > 0 {
		d.logger.Log(debuglog.Entry{Level: "warn", Component: "sandbox", Action: "sandbox.sweep", Error: strings.Join(problems, "; ")})
	}
}

func (d *Daemon) finishDiscard(ctx context.Context, run model.Run) {
	release, ok := d.tryBackgroundRunOp(run.ID)
	if !ok {
		return
	}
	defer release()
	b, err := d.boxOf(run)
	if err == nil {
		err = b.locked(ctx, func() error {
			if !b.run.Sandbox.Discard {
				return nil
			}
			return b.remove(ctx)
		})
	}
	if err != nil {
		d.logWorktreeKept(run, d.runHost(run), "remove failed", err)
		return
	}
	if fresh, err := d.store.GetRun(run.ID); err == nil {
		d.broadcastEvent("run.updated", &fresh)
	}
}

func (d *Daemon) pruneOrphanSandboxes(ctx context.Context, apply bool, res *ipc.PruneResult) {
	orphans, problems := d.orphanSandboxes(ctx)
	for _, problem := range problems {
		res.Warnings = append(res.Warnings, "list sandboxes: "+problem)
	}
	for _, orphan := range orphans {
		if apply {
			if err := orphan.remove(ctx); err != nil {
				res.Warnings = append(res.Warnings, "remove sandbox "+orphan.name+": "+err.Error())
				continue
			}
		}
		res.Sandboxes = append(res.Sandboxes, orphan.name)
	}
}

type orphanSandbox struct {
	name   string
	remove func(ctx context.Context) error
}

func (d *Daemon) orphanSandboxes(ctx context.Context) (orphans []orphanSandbox, problems []string) {
	prefix := sandbox.HomePrefix(d.cfg.BaseDir)
	for _, provider := range sandbox.Used(d.cfg.BaseDir) {
		tool, err := d.sandboxes.open(provider)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		listed, err := tool.List(ctx)
		if err != nil {
			problems = append(problems, string(provider)+": "+err.Error())
			continue
		}
		runs, err := d.store.ListRuns(allRuns)
		if err != nil {
			return nil, append(problems, err.Error())
		}
		for _, info := range listed {
			old := !info.Created.IsZero() && d.now().Sub(info.Created) > orphanMinAge
			named := slices.ContainsFunc(runs, func(run model.Run) bool { return run.Sandbox.Name == info.Name })
			if old && !named && strings.HasPrefix(info.Name, prefix) {
				orphans = append(orphans, orphanSandbox{name: info.Name, remove: func(ctx context.Context) error { return tool.Remove(ctx, info.Name) }})
			}
		}
	}
	return orphans, problems
}
