package daemon

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/resources"
)

const (
	snapshotTimeout      = 30 * time.Second
	snapshotMaxAge       = 2 * time.Minute
	harnessProbeTimeout  = 10 * time.Second
	harnessCacheDuration = 10 * time.Minute
	harnessRetryDuration = time.Minute
)

type harnessProbe struct {
	installed map[string]bool
	expiresAt time.Time
}

type placementState struct {
	goodSnapshot   *model.ResourceSnapshot
	goodSnapshotAt time.Time
	configModTime  time.Time
	scheduler      *config.SchedulerConfig
	harnesses      map[string]harnessProbe

	startingMu sync.Mutex
	starting   map[string]bool
}

func (d *Daemon) schedulerLoop(ctx context.Context) {
	var provisioning sync.WaitGroup
	defer provisioning.Wait()
	ticker := time.NewTicker(d.cfg.Scheduler.PollDuration())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-d.tickCh:
		}
		if _, wait, err := d.scheduleQueued(ctx); err == nil {
			provisioning.Add(1)
			go func() {
				defer provisioning.Done()
				wait()
			}()
		}
	}
}

func (d *Daemon) TickScheduler(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		placed, wait, err := d.scheduleQueued(ctx)
		if err != nil {
			return err
		}
		wait()
		if placed == 0 {
			return nil
		}
	}
}

func (d *Daemon) scheduleQueued(ctx context.Context) (placed int, wait func(), err error) {
	d.schedMu.Lock()
	defer d.schedMu.Unlock()

	snap, resErr := d.resourceSnapshot(ctx)
	if ctx.Err() != nil {
		return 0, nil, ctx.Err()
	}
	cfg := d.schedulingConfig()

	activeRuns, err := d.store.ListActiveRuns()
	if err != nil {
		return 0, nil, err
	}
	activeCounts := make(map[string]int)
	for _, r := range activeRuns {
		if !r.HoldsHostSlot() {
			continue
		}
		host := strings.TrimSpace(r.AssignedHost)
		if host == "" {
			host = "local"
		}
		activeCounts[host]++
	}

	hostList := d.hosts.ListAll(ctx, snap, activeCounts)
	d.syncHostWatchers(hostList)
	d.mu.Lock()
	d.lastSnapshot = snap
	d.lastHosts = hostList
	d.lastPollAt = time.Now().UTC()
	d.resourceErr = resErr
	d.mu.Unlock()

	queued, err := d.store.ListQueuedRuns()
	if err != nil {
		return 0, nil, err
	}

	now := d.now()
	var batch sync.WaitGroup
	for _, run := range queued {
		if run.NextRetryAt != nil && now.Before(*run.NextRetryAt) {
			continue
		}
		chosen, reason, ok := d.placeRun(ctx, snap, hostList, run, activeCounts, cfg)
		if !ok {
			d.noteQueueWait(run, reason)
			continue
		}
		if !d.claimHostStart(chosen) {
			continue
		}
		if !d.assignRun(&run, chosen, reason) {
			d.releaseHostStart(chosen)
			continue
		}
		activeCounts[chosen]++
		placed++
		batch.Add(1)
		go func() {
			defer batch.Done()
			d.provisionAndStart(ctx, run)
			d.releaseHostStart(chosen)
			d.TriggerTick()
		}()
	}

	updatedHosts := d.hosts.ListAll(ctx, snap, activeCounts)
	d.mu.Lock()
	d.lastHosts = updatedHosts
	d.mu.Unlock()
	d.broadcastEvent("snapshot", nil)

	return placed, batch.Wait, nil
}

func (d *Daemon) claimHostStart(host string) bool {
	d.placement.startingMu.Lock()
	defer d.placement.startingMu.Unlock()
	if d.placement.starting[host] {
		return false
	}
	if d.placement.starting == nil {
		d.placement.starting = make(map[string]bool)
	}
	d.placement.starting[host] = true
	return true
}

func (d *Daemon) releaseHostStart(host string) {
	d.placement.startingMu.Lock()
	defer d.placement.startingMu.Unlock()
	delete(d.placement.starting, host)
}

func (d *Daemon) hostStarting(host string) bool {
	d.placement.startingMu.Lock()
	defer d.placement.startingMu.Unlock()
	return d.placement.starting[host]
}

func (d *Daemon) resourceSnapshot(ctx context.Context) (*model.ResourceSnapshot, string) {
	start := time.Now()
	snapCtx, cancel := context.WithTimeout(ctx, snapshotTimeout)
	defer cancel()
	snap, err := d.resources.Snapshot(snapCtx)
	now := d.now()
	if err == nil && len(snap.AllHosts()) > 0 {
		d.placement.goodSnapshot, d.placement.goodSnapshotAt = snap, now
		return snap, ""
	}
	resErr := "empty resource snapshot"
	if err != nil {
		resErr = err.Error()
	}
	fallback := "local"
	if d.placement.goodSnapshot != nil && now.Sub(d.placement.goodSnapshotAt) <= snapshotMaxAge {
		fallback = "last snapshot"
		snap = d.placement.goodSnapshot
	} else {
		snap = &model.ResourceSnapshot{
			Local: &model.HostMetrics{
				Host:    "local",
				Alias:   "local",
				IsLocal: true,
				Verdict: "free",
				Reason:  "fallback local host",
			},
		}
	}
	d.logger.Log(debuglog.Entry{
		Level:      "warn",
		Component:  "scheduler",
		Action:     "resources.snapshot",
		DurationMS: time.Since(start).Milliseconds(),
		Error:      resErr,
		Details:    map[string]any{"fallback": fallback},
	})
	return snap, resErr
}

func (d *Daemon) schedulingConfig() *config.Config {
	cfg := *d.cfg
	if info, err := os.Stat(d.cfg.ConfigPath()); err == nil && !info.ModTime().Equal(d.placement.configModTime) {
		if fresh, lerr := config.Load(d.cfg.BaseDir); lerr == nil {
			d.placement.scheduler = &fresh.Scheduler
			d.placement.configModTime = info.ModTime()
		}
	}
	if d.placement.scheduler != nil {
		cfg.Scheduler = *d.placement.scheduler
	}
	return &cfg
}

func (d *Daemon) placeRun(ctx context.Context, snap *model.ResourceSnapshot, known []model.HostMetrics, run model.Run, activeCounts map[string]int, cfg *config.Config) (host, reason string, ok bool) {
	target := strings.TrimSpace(run.RequestedHost)
	if strings.TrimSpace(run.WorktreePath) != "" && strings.TrimSpace(run.AssignedHost) != "" {
		target = strings.TrimSpace(run.AssignedHost)
	}
	auto := target == "" || strings.EqualFold(target, "auto")

	excluded := make(map[string]string)
	for _, h := range resources.Hosts(snap, cfg) {
		if d.hostStarting(h.Alias) {
			excluded[h.Alias] = "host " + h.Alias + " is starting another run"
			continue
		}
		if h.IsLocal {
			if auto && !d.harnessOnLocal(ctx, run.Harness) {
				excluded[h.Alias] = "host " + h.Alias + " does not have " + run.Harness + " installed"
			}
			continue
		}
		if why := d.unfitRemote(ctx, h, known, run.Harness, auto); why != "" {
			excluded[h.Alias] = "host " + h.Alias + " " + why
		}
	}
	if auto && len(run.AvoidHosts) > 0 {
		avoiding := make(map[string]string, len(excluded)+len(run.AvoidHosts))
		for _, h := range run.AvoidHosts {
			avoiding[h] = "host " + h + " failed to start this run"
		}
		for h, why := range excluded {
			avoiding[h] = why
		}
		if host, reason, ok = resources.SelectHost(snap, target, run.Priority, activeCounts, cfg, avoiding); ok {
			return host, reason, true
		}
	}
	return resources.SelectHost(snap, target, run.Priority, activeCounts, cfg, excluded)
}

func (d *Daemon) unfitRemote(ctx context.Context, h model.HostMetrics, known []model.HostMetrics, harnessName string, auto bool) string {
	sshTarget, rexHost := d.hosts.ResolveTarget(h.Alias)
	if d.shouldSkipHostProbe(rexHost, d.now(), false) {
		return "is not answering Rex"
	}
	if !auto {
		return ""
	}
	if !slices.ContainsFunc(known, func(k model.HostMetrics) bool {
		return k.RexHost != "" && strings.EqualFold(k.RexHost, rexHost)
	}) {
		return "is not set up as a Rex host"
	}
	if installed, checked := d.harnessOnRemote(ctx, sshTarget, harnessName); checked && !installed {
		return "does not have " + harnessName + " installed"
	}
	return ""
}

func (d *Daemon) harnessOnLocal(ctx context.Context, name string) bool {
	for _, info := range d.harnesses.DetectLocal(ctx) {
		if info.Name == name {
			return info.Installed
		}
	}
	return true
}

func (d *Daemon) harnessOnRemote(ctx context.Context, sshTarget, name string) (installed, checked bool) {
	now := d.now()
	probe, cached := d.placement.harnesses[sshTarget]
	if !cached || !now.Before(probe.expiresAt) {
		probeCtx, cancel := context.WithTimeout(ctx, harnessProbeTimeout)
		infos, err := d.harnesses.DetectRemote(probeCtx, sshTarget)
		cancel()
		probe = harnessProbe{installed: make(map[string]bool), expiresAt: now.Add(harnessRetryDuration)}
		for _, info := range infos {
			if err == nil && info.Installed {
				probe.installed[info.Name] = true
				probe.expiresAt = now.Add(harnessCacheDuration)
			}
		}
		if d.placement.harnesses == nil {
			d.placement.harnesses = make(map[string]harnessProbe)
		}
		d.placement.harnesses[sshTarget] = probe
	}
	return probe.installed[name], len(probe.installed) > 0
}

func (d *Daemon) noteQueueWait(run model.Run, reason string) {
	msg := "queued: " + reason
	if run.StatusMsg == msg {
		return
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "scheduler",
		RunID:     run.ID,
		Host:      run.RequestedHost,
		Action:    "scheduler.wait",
		Details: map[string]any{
			"requested_host": run.RequestedHost,
			"priority":       string(run.Priority),
			"reason":         reason,
		},
	})
	run.StatusMsg = msg
	if d.saveIfStatus(&run, model.RunQueued) {
		d.broadcastEvent("run.updated", &run)
	}
}

func (d *Daemon) assignRun(run *model.Run, host, reason string) bool {
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "scheduler",
		RunID:     run.ID,
		Host:      host,
		Action:    "scheduler.select_host",
		Details: map[string]any{
			"requested_host": run.RequestedHost,
			"assigned_host":  host,
			"priority":       string(run.Priority),
			"reason":         reason,
		},
	})

	run.AssignedHost = host
	run.NextRetryAt = nil
	run.Status = model.RunProvisioning
	run.StatusMsg = "provisioning on " + host
	untrack := d.trackProvisioning(run.ID)
	if !d.saveIfStatus(run, model.RunQueued) {
		untrack()
		return false
	}
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: time.Now().UTC(),
		RunID:     run.ID,
		Type:      "provisioning",
		Status:    model.RunProvisioning,
		Message:   reason,
		Source:    "daemon",
	})
	d.broadcastEvent("run.updated", run)
	return true
}

func avoidFailedHost(run *model.Run) {
	requested := strings.TrimSpace(run.RequestedHost)
	if (requested != "" && !strings.EqualFold(requested, "auto")) || strings.TrimSpace(run.WorktreePath) != "" {
		return
	}
	if host := strings.TrimSpace(run.AssignedHost); host != "" && !slices.Contains(run.AvoidHosts, host) {
		run.AvoidHosts = append(run.AvoidHosts, host)
	}
}
