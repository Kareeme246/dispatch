package daemon

import (
	"context"
	"reflect"
	"slices"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
	"github.com/Kareeme246/dispatch/internal/store"
)

const (
	refreshLimit  = 75 * time.Second
	needsSandbox  = "runs agents only in a sandbox; set sandbox.provider on this machine"
	setupOnServer = "; run 'dispatch sandbox setup "
)

type sandboxNews struct {
	statuses []model.SandboxStatus
	required bool
	version  int
	told     int
	changed  chan struct{}
}

func (d *Daemon) sandboxesHere(ctx context.Context) ([]model.SandboxStatus, bool) {
	settings, err := d.sandboxSettings()
	required := err != nil || settings.Provider != model.SandboxNone
	providers := sandbox.Used(d.cfg.BaseDir)
	if err == nil && required && !slices.Contains(providers, settings.Provider) {
		providers = append(providers, settings.Provider)
	}
	statuses := []model.SandboxStatus{}
	for _, provider := range providers {
		statuses = append(statuses, d.sandboxStatus(ctx, provider))
	}
	return statuses, required
}

func (d *Daemon) noteSandboxes(ctx context.Context) sandboxNews {
	statuses, required := d.sandboxesHere(ctx)
	d.sandboxes.mu.Lock()
	defer d.sandboxes.mu.Unlock()
	news := &d.sandboxes.news
	if news.changed == nil || news.required != required || !reflect.DeepEqual(news.statuses, statuses) {
		if news.changed != nil {
			close(news.changed)
		}
		news.statuses, news.required, news.changed = statuses, required, make(chan struct{})
		news.version++
	}
	return *news
}

func (d *Daemon) toldSandboxes(version int) {
	d.sandboxes.mu.Lock()
	defer d.sandboxes.mu.Unlock()
	d.sandboxes.news.told = version
}

func (d *Daemon) refuseSubmission(ctx context.Context, run model.Run) *store.Refusal {
	if !run.Sandboxed() {
		if _, required := d.sandboxesHere(ctx); required {
			return &store.Refusal{Code: store.CodeNeedsSandbox, Message: "this server runs agents only in a sandbox"}
		}
		if !slices.Contains(d.usableHarnesses(ctx), run.Harness) {
			return &store.Refusal{Code: store.CodeNoHarness, Message: "harness " + run.Harness + " is not available"}
		}
		return nil
	}
	provider, err := run.SandboxProvider()
	if err != nil {
		return &store.Refusal{Code: store.CodeNoSandbox, Message: err.Error()}
	}
	if problem := d.sandboxProblem(ctx, provider, run.Harness); problem != "" {
		return &store.Refusal{Code: store.CodeNoSandbox, Message: problem}
	}
	return nil
}

func sandboxOnServer(alias string, run model.Run, server ipc.ServerState) string {
	if !run.Sandboxed() {
		if server.SandboxRequired {
			return alias + " " + needsSandbox
		}
		if !slices.Contains(server.Harnesses, run.Harness) {
			return noHarnessReason(alias, run.Harness)
		}
		return ""
	}
	problem := model.SandboxProblem(server.Sandboxes, run.Sandbox.Provider, run.Harness)
	if problem == "" {
		return ""
	}
	if !slices.ContainsFunc(server.Sandboxes, func(s model.SandboxStatus) bool { return s.Provider == run.Sandbox.Provider }) {
		problem += setupOnServer + string(run.Sandbox.Provider) + " --host " + alias + "'"
	}
	return alias + ": " + problem
}

func (d *Daemon) runFilesFor(ctx context.Context, params ipc.RunFilesParams) ([]ipc.RunFile, error) {
	if params.Refresh {
		d.refreshFromSandbox(ctx, params.ID)
	}
	d.saveUsage(ctx, params.ID)
	return d.runFiles(params.ID)
}

func (d *Daemon) saveUsage(ctx context.Context, runID string) {
	run, err := d.store.GetRun(runID)
	if err != nil {
		return
	}
	if err := d.usage.Save(ctx, run); err != nil {
		d.logger.LogRun(run.RunDir, debuglog.Entry{Level: "warn", Component: "harness", RunID: run.ID, Action: "harness.usage", Error: err.Error()})
	}
}

func (d *Daemon) refreshFromSandbox(ctx context.Context, runID string) {
	run, err := d.store.GetRun(runID)
	if err != nil || !run.Sandbox.Running || !run.Sandbox.Launched {
		return
	}
	b, err := d.boxOf(run)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, refreshLimit)
	defer cancel()
	_ = b.locked(ctx, func() error {
		if b.run.Sandbox.Running && b.run.Sandbox.Launched {
			_ = b.copyBack(ctx)
		}
		return nil
	})
}
