package daemon

import (
	"context"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

const handoffRetryDelay = 3 * time.Second

type serverLink struct {
	*link.Link
	push   chan struct{}
	copies chan struct{}
	cancel context.CancelFunc
	work   sync.WaitGroup

	mu      sync.Mutex
	last    link.Status
	pending map[string]bool
}

type linkSet struct {
	transport link.Transport
	pause     func(ctx context.Context, d time.Duration) error

	reconcileMu sync.Mutex
	mu          sync.Mutex
	ctx         context.Context
	active      map[string]*serverLink

	fileMu sync.Mutex
	files  map[string]*sync.Mutex

	freshMu sync.Mutex
	modTime time.Time
	fresh   *config.Config
}

func newLinkSet(cfg *config.Config, runner execx.Runner) *linkSet {
	return &linkSet{
		transport: link.Rex{Runner: runner, BaseDir: cfg.BaseDir},
		pause:     pauseFor,
		active:    make(map[string]*serverLink),
		files:     make(map[string]*sync.Mutex),
	}
}

func pauseFor(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (d *Daemon) freshConfig() *config.Config {
	d.links.freshMu.Lock()
	defer d.links.freshMu.Unlock()
	if info, err := os.Stat(d.cfg.ConfigPath()); err == nil && !info.ModTime().Equal(d.links.modTime) {
		if fresh, lerr := config.Load(d.cfg.BaseDir); lerr == nil {
			d.links.fresh, d.links.modTime = fresh, info.ModTime()
			d.hosts.SetHosts(fresh.Hosts)
		}
	}
	cfg := *d.cfg
	if d.links.fresh != nil {
		cfg.Scheduler, cfg.Hosts = d.links.fresh.Scheduler, d.links.fresh.Hosts
	}
	return &cfg
}

func (d *Daemon) startLinks(ctx context.Context) {
	if d.cfg.IsServer() {
		return
	}
	d.links.mu.Lock()
	d.links.ctx = ctx
	d.links.mu.Unlock()
	d.reconcileLinks(d.freshConfig())
}

func (d *Daemon) stopLinks() {
	d.links.reconcileMu.Lock()
	defer d.links.reconcileMu.Unlock()
	d.links.mu.Lock()
	active := d.links.active
	d.links.ctx, d.links.active = nil, make(map[string]*serverLink)
	d.links.mu.Unlock()
	var wg sync.WaitGroup
	for _, sl := range active {
		wg.Go(sl.stop)
	}
	wg.Wait()
}

func linkTarget(hc config.HostConfig) link.Target {
	target := link.Target{Alias: hc.Alias, SSH: hc.SSH, Socket: hc.Socket, RexHost: hc.RexHost}
	if target.SSH == "" {
		target.SSH = hc.ResourceHost
	}
	if target.RexHost == "" {
		target.RexHost = hc.Alias
	}
	return target
}

func linkHost(hc config.HostConfig) string {
	target := linkTarget(hc)
	if target.SSH != "" {
		return target.SSH
	}
	return target.RexHost
}

func (d *Daemon) reconcileLinks(cfg *config.Config) {
	d.links.reconcileMu.Lock()
	defer d.links.reconcileMu.Unlock()
	wanted := make(map[string]link.Target)
	for _, hc := range cfg.Hosts {
		if hc.Server {
			wanted[hc.Alias] = linkTarget(hc)
		}
	}
	d.links.mu.Lock()
	ctx := d.links.ctx
	var ended []*serverLink
	if ctx != nil {
		for alias, sl := range d.links.active {
			if target, ok := wanted[alias]; !ok || target != sl.Target {
				ended = append(ended, sl)
				delete(d.links.active, alias)
			} else {
				delete(wanted, alias)
			}
		}
	}
	d.links.mu.Unlock()
	for _, sl := range ended {
		sl.stop()
	}
	if ctx == nil || len(wanted) == 0 {
		return
	}
	masterID, err := d.cfg.MasterID()
	if err != nil {
		d.logger.Log(debuglog.Entry{Level: "error", Component: "link", Action: "link.start", Error: err.Error()})
		return
	}
	for alias, target := range wanted {
		d.links.mu.Lock()
		d.links.active[alias] = d.openLink(ctx, target, masterID)
		d.links.mu.Unlock()
	}
}

func (d *Daemon) openLink(ctx context.Context, target link.Target, masterID string) *serverLink {
	ctx, cancel := context.WithCancel(ctx)
	sl := &serverLink{
		push:    make(chan struct{}, 1),
		copies:  make(chan struct{}, 1),
		cancel:  cancel,
		pending: make(map[string]bool),
	}
	sl.Link = link.Start(ctx, target, link.Options{
		Transport: d.links.transport,
		MasterID:  masterID,
		Peer:      linkPeer{d},
		Pause:     d.links.pause,
	})
	sl.work.Go(func() { d.pushLoop(ctx, sl) })
	sl.work.Go(func() { d.copyLoop(ctx, sl) })
	return sl
}

func (sl *serverLink) stop() {
	sl.cancel()
	sl.Stop()
	sl.work.Wait()
}

func (sl *serverLink) ref() store.ServerRef {
	return store.ServerRef{Alias: sl.Target.Alias, RexHost: sl.Target.RexHost}
}

func kick(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (d *Daemon) serverLink(alias string) *serverLink {
	d.links.mu.Lock()
	defer d.links.mu.Unlock()
	return d.links.active[alias]
}

func (d *Daemon) serverLinks() []*serverLink {
	d.links.mu.Lock()
	defer d.links.mu.Unlock()
	out := make([]*serverLink, 0, len(d.links.active))
	for _, sl := range d.links.active {
		out = append(out, sl)
	}
	slices.SortFunc(out, func(a, b *serverLink) int { return strings.Compare(a.Target.Alias, b.Target.Alias) })
	return out
}

func (d *Daemon) serverClient(alias string) (*serverLink, *ipc.Client, error) {
	sl := d.serverLink(alias)
	if sl == nil {
		return nil, nil, &link.OfflineError{Alias: alias, State: link.Offline}
	}
	client, err := sl.Client()
	return sl, client, err
}

func (d *Daemon) reconnectLinks() {
	for _, sl := range d.serverLinks() {
		sl.Reconnect()
	}
}

type linkPeer struct{ d *Daemon }

func (p linkPeer) Cursor(alias string) (string, int64, error) {
	cursor, err := p.d.store.ServerCursor(alias)
	return cursor.Epoch, cursor.Rev, err
}

func (p linkPeer) Apply(target link.Target, set ipc.ServerChanges) error {
	return p.d.applyChanges(store.ServerRef{Alias: target.Alias, RexHost: target.RexHost}, set)
}

func (p linkPeer) LinkChanged(status link.Status) {
	d := p.d
	sl := d.serverLink(status.Alias)
	if sl == nil {
		return
	}
	sl.mu.Lock()
	last := sl.last
	sl.last = status
	sl.mu.Unlock()
	if last.State != status.State || last.Detail != status.Detail {
		level := "info"
		if status.State != link.Ready {
			level = "warn"
		}
		d.logger.Log(debuglog.Entry{
			Level:     level,
			Component: "link",
			Host:      status.Alias,
			Action:    "link." + string(status.State),
			Error:     status.Detail,
			Details:   map[string]any{"version": status.Version},
		})
	}
	sameServer := last.State == status.State && last.Server.MaxRuns == status.Server.MaxRuns &&
		last.Server.SlotsInUse == status.Server.SlotsInUse && last.Server.QueuedRuns == status.Server.QueuedRuns &&
		slices.Equal(last.Server.Harnesses, status.Server.Harnesses) &&
		last.Server.SandboxRequired == status.Server.SandboxRequired && reflect.DeepEqual(last.Server.Sandboxes, status.Server.Sandboxes)
	if status.State == link.Ready {
		kick(sl.push)
		if last.State != link.Ready {
			kick(sl.copies)
			d.recheckMirrors(status.Alias)
		}
	}
	if !sameServer {
		d.TriggerTick()
		d.broadcastEvent("snapshot", nil)
	}
}

func (d *Daemon) applyChanges(ref store.ServerRef, set ipc.ServerChanges) error {
	changes, err := d.store.ApplyChanges(ref, set.ChangeSet)
	for _, change := range changes {
		d.mirrorChanged(change)
	}
	return err
}

func (d *Daemon) applyReply(ref store.ServerRef, epoch string, record model.Run) (model.Run, error) {
	change, applied, err := d.store.ApplyMirror(ref, epoch, record)
	if err != nil {
		return model.Run{}, err
	}
	if applied {
		d.mirrorChanged(change)
	}
	return d.store.GetRun(record.ID)
}

func (d *Daemon) mirrorChanged(change store.MirrorChange) {
	run := change.Run
	shown := d.shown(run)
	d.broadcastEvent("run.updated", &shown)
	if (run.Status != change.Prev.Status || !reflect.DeepEqual(run.Actions, change.Prev.Actions)) && filesSettled(run.Status) {
		d.queueCopy(run)
	}
	if url := syncedBoardURL(run); url != "" && url != syncedBoardURL(change.Prev) {
		d.openMirrorBoard(run, url)
	}
}

func (d *Daemon) recheckMirrors(alias string) {
	runs, err := d.store.ListRuns(store.RunFilter{})
	if err != nil {
		return
	}
	for _, run := range runs {
		if run.Owner == alias && awaitsDelivery(run.Status) {
			d.TriggerDeliveryCheck(run.ID)
		}
	}
}
