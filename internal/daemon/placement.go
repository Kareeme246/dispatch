package daemon

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/resources"
)

func (d *Daemon) readyServers(activeCounts map[string]int, runs []model.Run) map[string]link.Status {
	servers := make(map[string]link.Status)
	for _, sl := range d.serverLinks() {
		status := sl.Status()
		alias := sl.Target.Alias
		servers[alias] = status
		if status.State != link.Ready {
			continue
		}
		used := status.Server.SlotsInUse + status.Server.QueuedRuns
		for _, run := range runs {
			if run.Owner == alias && run.Handoff == model.HandoffSending {
				used++
			}
		}
		activeCounts[alias] = used
	}
	return servers
}

func placementTarget(run model.Run) string {
	if run.HasWorkspace() && strings.TrimSpace(run.AssignedHost) != "" {
		return strings.TrimSpace(run.AssignedHost)
	}
	return strings.TrimSpace(run.RequestedHost)
}

func tartCountsByHost(runs []model.Run) map[string]int {
	counts := make(map[string]int)
	for _, r := range runs {
		if r.Sandbox.Provider != model.SandboxTart {
			continue
		}
		owner := strings.TrimSpace(r.Owner)
		if owner != "" && (r.Handoff == model.HandoffSending || (r.Handoff == "" && r.Status == model.RunQueued)) {
			counts[owner]++
			continue
		}
		if !r.HoldsHostSlot() {
			continue
		}
		host := strings.TrimSpace(r.AssignedHost)
		if host == "" {
			host = owner
		}
		if host == "" {
			host = "local"
		}
		counts[host]++
	}
	return counts
}

func serverTartLimit(state ipc.ServerState) int {
	for _, s := range state.Sandboxes {
		if s.Provider == model.SandboxTart && s.MaxActive > 0 {
			return s.MaxActive
		}
	}
	return 2
}

func tartLimitReason(limit int) string {
	if limit <= 1 {
		return "tart macOS VM limit reached (1/1)"
	}
	return fmt.Sprintf("tart macOS VM limit reached (%d/%d)", limit, limit)
}

func (d *Daemon) placeRun(ctx context.Context, snap *model.ResourceSnapshot, run model.Run, activeCounts map[string]int, tartCounts map[string]int, cfg *config.Config, servers map[string]link.Status) (host, reason string, ok bool) {
	target := placementTarget(run)
	auto := target == "" || strings.EqualFold(target, "auto")
	if !auto {
		if hc, known := d.hosts.Find(target); known && hc.Server {
			return placeOnServer(hc.Alias, run, servers[hc.Alias], tartCounts[hc.Alias])
		}
	}

	snap = withServers(snap, cfg, servers)
	placing := *cfg
	excluded := make(map[string]string)
	named := auto
	localTartLimit := d.tartVMLimit()
	for _, h := range resources.Hosts(snap, cfg) {
		named = named || resources.Matches(h, target)
		switch status, server := servers[h.Alias]; {
		case d.hostStarting(h.Alias):
			excluded[h.Alias] = "host " + h.Alias + " is starting another run"
		case h.IsLocal && run.Sandboxed():
			if why := d.sandboxProblem(ctx, run.Sandbox.Provider, run.Harness); why != "" {
				excluded[h.Alias] = h.Alias + ": " + why
			} else if run.Sandbox.Provider == model.SandboxTart && tartCounts["local"] >= localTartLimit {
				excluded[h.Alias] = h.Alias + ": " + tartLimitReason(localTartLimit)
			}
		case h.IsLocal:
			if auto && !d.harnessOnLocal(ctx, run.Harness) {
				excluded[h.Alias] = "host " + h.Alias + " does not have " + run.Harness + " installed"
			}
		case !server:
			name := model.HostDisplayName(h.Alias, nil)
			if !auto {
				name = target
			}
			excluded[h.Alias] = notSetUp(name)
		default:
			if _, why, fit := placeOnServer(h.Alias, run, status, tartCounts[h.Alias]); !fit {
				excluded[h.Alias] = why
			} else if project, err := d.runProject(run); err == nil {
				if why := cannotClone(project, h.Alias); why != "" {
					excluded[h.Alias] = why
				}
			}
			placing.Scheduler = resources.WithLimit(placing.Scheduler, h, status.Server.MaxRuns)
		}
	}
	if !named {
		return "", notSetUp(target), false
	}
	if auto && len(run.AvoidHosts) > 0 {
		avoiding := make(map[string]string, len(excluded)+len(run.AvoidHosts))
		for _, h := range run.AvoidHosts {
			avoiding[h] = "host " + h + " failed to start this run"
		}
		for h, why := range excluded {
			avoiding[h] = why
		}
		if host, reason, ok = resources.SelectHost(snap, target, run.Priority, activeCounts, &placing, avoiding); ok {
			return host, reason, true
		}
	}
	return resources.SelectHost(snap, target, run.Priority, activeCounts, &placing, excluded)
}

func notSetUp(alias string) string {
	return "host " + alias + " is not set up; run dispatch server setup " + alias
}

func placeOnServer(alias string, run model.Run, status link.Status, tartUsed int) (host, reason string, ok bool) {
	switch {
	case status.State == link.NeedsUpdate:
		return "", alias + " needs an update; run dispatch server update " + alias, false
	case status.State != link.Ready:
		return "", "waiting for " + alias + " to come online", false
	}
	if why := sandboxOnServer(alias, run, status.Server); why != "" {
		return "", why, false
	}
	if run.Sandbox.Provider == model.SandboxTart {
		limit := serverTartLimit(status.Server)
		if tartUsed >= limit {
			return "", alias + ": " + tartLimitReason(limit), false
		}
	}
	return alias, "requested " + alias, true
}

func withServers(snap *model.ResourceSnapshot, cfg *config.Config, servers map[string]link.Status) *model.ResourceSnapshot {
	extended := *snap
	extended.Hosts = slices.Clone(snap.Hosts)
	measured := make(map[string]bool)
	for i, h := range resources.Hosts(&model.ResourceSnapshot{Hosts: extended.Hosts}, cfg) {
		measured[h.Alias] = true
		if _, server := servers[h.Alias]; server && strings.EqualFold(h.Verdict, "unreachable") {
			extended.Hosts[i].Verdict = ""
		}
	}
	for _, hc := range cfg.Hosts {
		if _, server := servers[hc.Alias]; server && !measured[hc.Alias] {
			extended.Hosts = append(extended.Hosts, model.HostMetrics{Host: linkHost(hc), Alias: hc.Alias})
		}
	}
	return &extended
}
