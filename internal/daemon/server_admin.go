package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/hosts"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

func (d *Daemon) serverAdmin(ctx context.Context, req ipc.Request) (ipc.Response, bool) {
	if d.cfg.IsServer() {
		return ipc.Response{}, false
	}
	switch req.Method {
	case "servers.list":
		return reply(d.listServers(), nil), true
	case "servers.limit":
		return serve(req, func(p ipc.ServerLimitParams) (ipc.ServerState, error) { return d.limitServer(ctx, p) }), true
	case "servers.import":
		return serve(req, func(p ipc.ServerAliasParams) (ipc.ServerImportResult, error) { return d.importTo(ctx, p.Alias) }), true
	case "servers.forget":
		return serve(req, func(p ipc.ServerAliasParams) ([]string, error) { return d.forgetServer(p) }), true
	default:
		return ipc.Response{}, false
	}
}

func (d *Daemon) listServers() []model.HostMetrics {
	cfg := d.freshConfig()
	d.reconcileLinks(cfg)
	d.mu.RLock()
	list := slices.Clone(d.lastHosts)
	d.mu.RUnlock()
	for _, hc := range cfg.Hosts {
		if !slices.ContainsFunc(list, func(h model.HostMetrics) bool { return strings.EqualFold(h.Alias, hc.Alias) }) {
			list = append(list, model.HostMetrics{Alias: hc.Alias, Host: linkTarget(hc).SSH, RexHost: hc.RexHost})
		}
	}
	list = slices.DeleteFunc(list, func(h model.HostMetrics) bool { return h.IsLocal })
	return d.describeLinks(list)
}

func (d *Daemon) limitServer(ctx context.Context, params ipc.ServerLimitParams) (ipc.ServerState, error) {
	sl, client, err := d.serverClient(params.Alias)
	if err != nil {
		return ipc.ServerState{}, err
	}
	var state ipc.ServerState
	if _, err := client.Call(ctx, "server.configure", ipc.ServerConfigureParams{MaxRuns: params.MaxRuns}, &state); err != nil {
		return state, unanswered(params.Alias, err)
	}
	sl.Update(func(s *ipc.ServerState) { *s = state })
	return state, nil
}

func leftOn(run model.Run, hc config.HostConfig) bool {
	return !run.IsMirror() && !run.RunsHere() && hosts.Names(hc, run.AssignedHost)
}

func (d *Daemon) importTo(ctx context.Context, alias string) (ipc.ServerImportResult, error) {
	res := ipc.ServerImportResult{Imported: []string{}}
	cfg := d.freshConfig()
	d.reconcileLinks(cfg)
	at := slices.IndexFunc(cfg.Hosts, func(hc config.HostConfig) bool { return hc.Alias == alias })
	if at < 0 {
		return res, fmt.Errorf("host %s is not configured", alias)
	}
	sl, client, err := d.serverClient(alias)
	if err != nil {
		return res, err
	}
	runs, err := d.store.ListRuns(store.RunFilter{Owned: true})
	if err != nil {
		return res, err
	}
	for _, run := range runs {
		if !leftOn(run, cfg.Hosts[at]) || run.Status.IsTerminal() && strings.TrimSpace(run.WorktreePath) == "" {
			continue
		}
		if err := d.importOne(ctx, sl, client, run, cfg); err != nil {
			res.Failed = append(res.Failed, ipc.ResumeFailure{RunID: run.ID, Error: err.Error()})
			continue
		}
		res.Imported = append(res.Imported, run.ID)
	}
	return res, nil
}

func (d *Daemon) importOne(ctx context.Context, sl *serverLink, client *ipc.Client, run model.Run, cfg *config.Config) error {
	release, err := d.beginRunOp(ctx, run.ID, "moving to "+sl.Target.Alias)
	if err != nil {
		return err
	}
	defer release()
	if run, err = d.store.GetRun(run.ID); err != nil {
		return err
	}
	if run.Status.IsActive() {
		return fmt.Errorf("run %s is still %s", run.ID, run.Status)
	}
	project, err := d.runProject(run)
	if err != nil {
		return err
	}
	outbound := run
	outbound.Repo = project.RunRepo()
	outbound.Repo.Path = worktree.ResolveRepoPath(project, sl.Target.Alias, cfg)
	if outbound.HookPrompts == (model.HookPrompts{}) {
		outbound.HookPrompts = d.chosenHookPrompts(run)
	}
	params := ipc.ServerImportParams{Run: outbound}
	if params.Papers, err = readPapers(run); err != nil {
		return err
	}
	var record model.Run
	epoch, err := client.Call(ctx, "server.import", params, &record)
	if err != nil {
		return err
	}
	adopted, err := d.store.AdoptImported(run.ID, sl.ref(), epoch, record)
	if err != nil && !errors.Is(err, store.ErrHandoffMoved) {
		return err
	}
	if err == nil {
		d.logHandoff(adopted, "handoff.imported", "", nil)
		d.broadcastEvent("run.updated", &adopted)
	}
	return nil
}

func (d *Daemon) editHost(alias string, change func(*config.HostConfig)) error {
	saved, err := config.Load(d.cfg.BaseDir)
	if err == nil {
		err = saved.Update(func(c *config.Config) {
			for i := range c.Hosts {
				if c.Hosts[i].Alias == alias {
					change(&c.Hosts[i])
				}
			}
		})
	}
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	d.reconcileLinks(d.freshConfig())
	return nil
}

func (d *Daemon) forgetServer(params ipc.ServerAliasParams) ([]string, error) {
	if !params.Force {
		if err := d.store.ServerInUse(params.Alias); err != nil {
			return nil, err
		}
	}
	var socket string
	err := d.editHost(params.Alias, func(hc *config.HostConfig) {
		if hc.Server {
			socket = hc.Socket
		}
		hc.Server, hc.Socket = false, ""
	})
	if err != nil {
		return nil, err
	}
	changes, err := d.store.ForgetServer(store.ServerRef{Alias: params.Alias}, params.Force)
	if err != nil {
		if socket != "" {
			err = errors.Join(err, d.editHost(params.Alias, func(hc *config.HostConfig) { hc.Server, hc.Socket = true, socket }))
		}
		return nil, err
	}
	cancelled := []string{}
	for _, change := range changes {
		if change.Run.Status != change.Prev.Status || change.Prev.Handoff != "" {
			cancelled = append(cancelled, change.Run.ID)
		}
		d.broadcastEvent("run.updated", &change.Run)
	}
	d.logger.Log(debuglog.Entry{Level: "info", Component: "link", Host: params.Alias, Action: "server.removed", Details: map[string]any{"cancelled": cancelled}})
	d.TriggerTick()
	return cancelled, nil
}
