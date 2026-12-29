package daemon

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func (d *Daemon) runProject(run model.Run) (model.Project, error) {
	stored, err := d.store.GetProject(run.Project)
	project, ok := run.RepoProject()
	if !ok {
		if err != nil {
			return model.Project{}, fmt.Errorf("load project: %w", err)
		}
		return stored, nil
	}
	if err == nil {
		project.Sources = stored.Sources
		project.HostPaths = stored.HostPaths
	}
	return project, nil
}

func (d *Daemon) runsHere(filter store.RunFilter) ([]model.Run, error) {
	filter.Owned = true
	runs, err := d.store.ListRuns(filter)
	return slices.DeleteFunc(runs, func(r model.Run) bool { return !r.RunsHere() }), err
}

func mayTouch(run model.Run) error {
	switch {
	case run.Owner != "":
		return fmt.Errorf("run %s belongs to %s", run.ID, run.Owner)
	case run.RunsHere(), run.Status.IsTerminal() && strings.TrimSpace(run.WorktreePath) == "" && !hasPaneIDs(run):
		return nil
	default:
		return fmt.Errorf("run %s was started on %s by an older Dispatch; run `dispatch server setup %s` to manage it", run.ID, run.AssignedHost, run.AssignedHost)
	}
}

func (d *Daemon) beginOwnedOp(ctx context.Context, runID, op string) (func(), error) {
	release, err := d.beginRunOp(ctx, runID, op)
	if err != nil {
		return nil, err
	}
	run, err := d.store.GetRun(runID)
	if err == nil {
		err = mayTouch(run)
	}
	if err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (d *Daemon) logRun(run model.Run, entry debuglog.Entry) {
	if run.IsMirror() {
		d.logger.Log(entry)
		return
	}
	d.logger.LogRun(run.RunDir, entry)
}

func (d *Daemon) appendEvent(run model.Run, ev model.RunEvent) {
	if !run.IsMirror() {
		_ = d.store.AppendEvent(run.RunDir, ev)
	}
}

func (d *Daemon) cancelUnmanaged(run model.Run) (model.Run, error) {
	now := d.now()
	run.Status = model.RunCancelled
	run.StatusMsg = "cancelled here only; check " + run.AssignedHost + " for a running agent"
	run.FinishedAt = &now
	run, err := d.commitRun(run)
	if err != nil {
		return run, err
	}
	d.appendEvent(run, model.RunEvent{Timestamp: now, RunID: run.ID, Type: "cancelled", Status: run.Status, Message: run.StatusMsg, Source: "user"})
	d.broadcastEvent("run.updated", &run)
	return run, nil
}

func (d *Daemon) chosenHookPrompts(run model.Run) model.HookPrompts {
	var out model.HookPrompts
	if strings.TrimSpace(run.DesignHook) != "" {
		if hook, ok := d.cfg.FindDesignHook(run.DesignHook); ok {
			out.Design = &model.HookPrompt{Name: hook.Name, Label: hook.Label, Prompt: hook.Prompt}
		}
	}
	if run.Task.Delivers() {
		if hook, ok := d.cfg.FindReviewHook(d.cfg.RunDelivery(run).Review); ok {
			out.Review = &model.HookPrompt{Name: hook.Name, Label: hook.Label, Prompt: hook.Prompt}
		}
	}
	return out
}

func withHookPrompt(hooks []config.HookConfig, chosen *model.HookPrompt) []config.HookConfig {
	if chosen == nil {
		return hooks
	}
	return append([]config.HookConfig{{Name: chosen.Name, Label: chosen.Label, Prompt: chosen.Prompt}}, hooks...)
}
