package daemon

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func (d *Daemon) scheduleSlots(ctx context.Context) (placed int, wait func(), err error) {
	d.noteSandboxes(ctx)
	runs, err := d.runsHere(store.RunFilter{})
	if err != nil {
		return 0, nil, err
	}
	taken := 0
	tartTaken := 0
	for _, run := range runs {
		if run.Status != model.RunQueued && run.HoldsHostSlot() {
			taken++
			if run.Sandbox.Provider == model.SandboxTart {
				tartTaken++
			}
		}
	}
	queued, err := d.store.ListQueuedRuns()
	if err != nil {
		return 0, nil, err
	}
	limit, tartLimit, now := d.runLimit(), d.tartVMLimit(), d.now()
	var batch sync.WaitGroup
	for _, run := range queued {
		if run.NextRetryAt != nil && now.Before(*run.NextRetryAt) || !run.RunsHere() {
			continue
		}
		if taken >= limit {
			d.noteQueueWait(run, slotsTakenReason(limit))
			continue
		}
		if run.Sandbox.Provider == model.SandboxTart && tartTaken >= tartLimit {
			d.noteQueueWait(run, tartLimitReason(tartLimit))
			continue
		}
		if run.Sandboxed() {
			if why := d.sandboxProblem(ctx, run.Sandbox.Provider, run.Harness); why != "" {
				d.noteQueueWait(run, why)
				continue
			}
		}
		if d.startOn(ctx, &batch, run, "local", "a slot is free") {
			taken++
			if run.Sandbox.Provider == model.SandboxTart {
				tartTaken++
			}
			placed++
		}
	}
	d.mu.Lock()
	d.lastHosts = []model.HostMetrics{{
		Host:       "local",
		Alias:      "local",
		IsLocal:    true,
		Verdict:    "free",
		Reason:     fmt.Sprintf("%d of %d slots in use", taken, limit),
		ActiveRuns: taken,
	}}
	d.lastPollAt = time.Now().UTC()
	d.mu.Unlock()
	d.broadcastEvent("snapshot", nil)
	return placed, batch.Wait, nil
}

func slotsTakenReason(limit int) string {
	switch limit {
	case 0:
		return "this server is set to take no runs"
	case 1:
		return "the only slot is in use"
	default:
		return fmt.Sprintf("all %d slots are in use", limit)
	}
}

func (d *Daemon) startOn(ctx context.Context, batch *sync.WaitGroup, run model.Run, host, reason string) bool {
	if !d.claimHostStart(host) {
		return false
	}
	if !d.assignRun(&run, host, reason) {
		d.releaseHostStart(host)
		return false
	}
	batch.Add(1)
	go func() {
		defer batch.Done()
		d.provisionAndStart(ctx, run)
		d.releaseHostStart(host)
		d.TriggerTick()
	}()
	return true
}

func (d *Daemon) onHost(doing, host string) string {
	if d.cfg.IsServer() {
		return doing
	}
	return doing + " on " + host
}
