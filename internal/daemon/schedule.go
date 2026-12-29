package daemon

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

const (
	snapshotTimeout = 30 * time.Second
	snapshotMaxAge  = 2 * time.Minute
)

type placementState struct {
	goodSnapshot   *model.ResourceSnapshot
	goodSnapshotAt time.Time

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
	if d.cfg.IsServer() {
		return d.scheduleSlots(ctx)
	}

	snap, resErr := d.resourceSnapshot(ctx)
	if ctx.Err() != nil {
		return 0, nil, ctx.Err()
	}
	cfg := d.freshConfig()
	d.reconcileLinks(cfg)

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

	hostList := d.describeSandboxes(ctx, d.describeLinks(d.hosts.ListAll(ctx, snap, activeCounts)))
	d.mu.Lock()
	d.lastSnapshot = snap
	d.lastHosts = hostList
	d.lastPollAt = time.Now().UTC()
	d.resourceErr = resErr
	d.mu.Unlock()

	queued, err := d.store.ListRuns(store.RunFilter{Status: model.RunQueued, Owned: true})
	if err != nil {
		return 0, nil, err
	}
	servers := d.readyServers(activeCounts, activeRuns)
	tartCounts := tartCountsByHost(activeRuns)

	now := d.now()
	var batch sync.WaitGroup
	for _, run := range queued {
		if run.NextRetryAt != nil && now.Before(*run.NextRetryAt) {
			continue
		}
		if err := mayTouch(run); err != nil {
			d.noteQueueWait(run, err.Error())
			continue
		}
		chosen, reason, ok := d.placeRun(ctx, snap, run, activeCounts, tartCounts, cfg, servers)
		if !ok {
			d.noteQueueWait(run, reason)
			continue
		}
		if sl := d.serverLink(chosen); sl != nil {
			if d.handOff(run, sl, reason) {
				activeCounts[chosen]++
				if run.Sandbox.Provider == model.SandboxTart {
					tartCounts[chosen]++
				}
				placed++
			}
			continue
		}
		if d.startOn(ctx, &batch, run, chosen, reason) {
			activeCounts[chosen]++
			if run.Sandbox.Provider == model.SandboxTart {
				tartCounts[chosen]++
			}
			placed++
		}
	}

	updatedHosts := d.describeSandboxes(ctx, d.describeLinks(d.hosts.ListAll(ctx, snap, activeCounts)))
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

func (d *Daemon) harnessOnLocal(ctx context.Context, name string) bool {
	for _, info := range d.harnesses.DetectLocal(ctx) {
		if info.Name == name {
			return info.Installed
		}
	}
	return true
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
	run.StatusMsg = d.onHost("provisioning", host)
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
	if (requested != "" && !strings.EqualFold(requested, "auto")) || run.HasWorkspace() {
		return
	}
	if host := strings.TrimSpace(run.AssignedHost); host != "" && !slices.Contains(run.AvoidHosts, host) {
		run.AvoidHosts = append(run.AvoidHosts, host)
	}
}
