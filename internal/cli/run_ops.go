package cli

import (
	"context"
	"errors"

	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

var errDaemonBusy = errors.New("the dispatch daemon is running but not answering; try again in a moment")

type runOps interface {
	FocusRun(ctx context.Context, id, viewerBlock string) (ipc.FocusRunResult, error)
	CancelRun(ctx context.Context, id string) (model.Run, error)
	SuspendRun(ctx context.Context, id string) (model.Run, error)
	CloseRunWithOptions(ctx context.Context, params ipc.CloseRunParams) (ipc.CloseRunResult, error)
	CleanupRunWithOptions(ctx context.Context, params ipc.CleanupRunParams) (model.Run, error)
	ReleaseRun(ctx context.Context, params ipc.ReleaseRunParams) (ipc.CloseRunResult, error)
	FinishRun(ctx context.Context, params ipc.FinishRunParams) (ipc.FinishRunResult, error)
	StartReview(ctx context.Context, params ipc.StartReviewParams) (ipc.StartReviewResult, error)
	ReprioritizeRun(ctx context.Context, id string, priority model.Priority) (model.Run, error)
	Prune(ctx context.Context, params ipc.PruneParams) (ipc.PruneResult, error)
}

func (a *app) opsForRun(ctx context.Context, runID string) (runOps, error) {
	if a.client.Ping(ctx) {
		return a.client, nil
	}
	if a.needsDaemon(runID) {
		return a.daemonOps(ctx)
	}
	return a.inProcess()
}

func (a *app) daemonOps(ctx context.Context) (runOps, error) {
	if err := a.ensureDaemon(ctx); err != nil {
		return nil, err
	}
	return a.client, nil
}

func (a *app) needsDaemon(runID string) bool {
	if a.cfg.IsServer() {
		return true
	}
	run, err := a.store.GetRun(runID)
	return err == nil && run.IsMirror()
}

func (a *app) inProcess() (*daemon.Daemon, error) {
	if daemon.IsLockHeld(a.cfg) {
		return nil, errDaemonBusy
	}
	return daemon.New(a.cfg, a.store, a.runner), nil
}
