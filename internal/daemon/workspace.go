package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

type workspace interface {
	inspect(ctx context.Context, deliveredHead string) (worktree.Status, error)
	lastKnown(ctx context.Context) (worktree.Status, error)
	giveBack(ctx context.Context, force bool) error
	reassignedTo() (string, error)
}

func (d *Daemon) workspaceOf(run model.Run) (workspace, error) {
	provider, err := run.SandboxProvider()
	if err != nil {
		return nil, err
	}
	switch provider {
	case model.SandboxNone:
		return hostWorktree{d: d, run: run, path: strings.TrimSpace(run.WorktreePath)}, nil
	case model.SandboxDocker, model.SandboxOpenShell, model.SandboxTart:
		return d.boxOf(run)
	default:
		return nil, fmt.Errorf("run %s: unknown sandbox provider %q", run.ID, provider)
	}
}

type hostWorktree struct {
	d    *Daemon
	run  model.Run
	path string
}

func (w hostWorktree) inspect(ctx context.Context, deliveredHead string) (worktree.Status, error) {
	return w.d.worktree.Inspect(ctx, w.path, deliveredHead)
}

func (w hostWorktree) lastKnown(ctx context.Context) (worktree.Status, error) {
	return w.inspect(ctx, "")
}

func (w hostWorktree) giveBack(ctx context.Context, force bool) error {
	project, err := w.d.runProject(w.run)
	if err != nil {
		return err
	}
	err = w.d.returnLease(ctx, w.run, worktree.ExpandHome(project.LocalPath), w.path, force)
	if isWorktreeAlreadyReturnedErr(err) {
		return nil
	}
	return err
}

func (w hostWorktree) reassignedTo() (string, error) {
	return w.d.newerWorktreeOwner(w.run, w.d.runHost(w.run), w.path)
}
