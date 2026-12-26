package resources

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

type fakeRunner struct {
	stdout  []byte
	stderr  []byte
	err     error
	lastBin string
	lastArg []string
}

func (f *fakeRunner) Run(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
	f.lastBin = name
	f.lastArg = append([]string(nil), args...)
	return f.stdout, f.stderr, f.err
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return "/usr/local/bin/" + file, nil
}

func TestClientSnapshotJSONParsing(t *testing.T) {
	payload := `{
		"header": "resource-monitor-axi · 11:01 · 2 live · 0 stale",
		"generatedAt": "2026-12-11T17:01:27.847Z",
		"local": {
			"host": "workstation.local",
			"verdict": "free",
			"cpuPct": 23,
			"memPct": 50,
			"memPressure": "normal",
			"gpuPct": 10,
			"load1": 4.32,
			"load5": 4.23,
			"cores": 11,
			"diskFreeGB": 37,
			"simsFree": 2,
			"reason": "spare capacity"
		},
		"hosts": [
			{
				"host": "worker1.local",
				"verdict": "free",
				"cpuPct": 3,
				"memPct": 38,
				"memPressure": "normal",
				"cores": 14,
				"diskFreeGB": 102,
				"simsFree": 2,
				"reason": "spare capacity"
			}
		],
		"summary": "1 free, 0 busy, 0 saturated, 0 unreachable"
	}`

	runner := &fakeRunner{stdout: []byte(payload)}
	client := NewClient(runner)

	snap, err := client.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot returned error: %v", err)
	}
	if runner.lastBin != "resource-monitor-axi" {
		t.Fatalf("expected binary resource-monitor-axi, got %q", runner.lastBin)
	}
	if len(runner.lastArg) != 1 || runner.lastArg[0] != "--json" {
		t.Fatalf("expected args [--json], got %v", runner.lastArg)
	}
	if snap.Local == nil {
		t.Fatal("expected non-nil Local metrics")
	}
	if snap.Local.Host != "workstation.local" || !snap.Local.IsLocal || snap.Local.Alias != "local" {
		t.Fatalf("unexpected local host: %+v", snap.Local)
	}
	if snap.Local.CPUPct != 23 || snap.Local.MemPct != 50 {
		t.Fatalf("unexpected local metrics: cpu=%v mem=%v", snap.Local.CPUPct, snap.Local.MemPct)
	}
	if len(snap.Hosts) != 1 || snap.Hosts[0].Host != "worker1.local" || snap.Hosts[0].Alias != "worker1.local" {
		t.Fatalf("unexpected remote hosts: %+v", snap.Hosts)
	}
}

func TestClientSnapshotError(t *testing.T) {
	runner := &fakeRunner{stderr: []byte("daemon unavailable"), err: errors.New("exit status 1")}
	client := NewClient(runner)
	if _, err := client.Snapshot(context.Background()); err == nil {
		t.Fatal("expected error from Snapshot")
	}
}

func TestSelectHostAutoScoring(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch-test")
	cfg.Hosts = []config.HostConfig{
		{Alias: "worker1", ResourceHost: "worker1.local", RexHost: "worker1"},
	}

	snap := &model.ResourceSnapshot{
		Local: &model.HostMetrics{
			Host:    "workstation.local",
			Alias:   "local",
			IsLocal: true,
			Verdict: "free",
			CPUPct:  25,
			MemPct:  40,
		},
		Hosts: []model.HostMetrics{
			{
				Host:    "worker1.local",
				Verdict: "free",
				CPUPct:  10,
				MemPct:  30,
			},
		},
	}

	chosen, _, ok := SelectHost(snap, "auto", model.PriorityNormal, map[string]int{"local": 0, "worker1": 0}, cfg, nil)
	if !ok {
		t.Fatal("expected auto selection to succeed")
	}
	if chosen != "worker1" {
		t.Fatalf("expected worker1 with lower score, got %q", chosen)
	}

	chosen, _, ok = SelectHost(snap, "", model.PriorityNormal, map[string]int{"local": 0, "worker1": 2}, cfg, nil)
	if !ok {
		t.Fatal("expected auto selection with empty host to succeed")
	}
	if chosen != "local" {
		t.Fatalf("expected local when worker1 has 2 active runs, got %q", chosen)
	}
}

func TestSelectHostAutoPrefersFreeOverBusyForCritical(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch-test")
	cfg.Scheduler.AllowBusyForCritical = true
	snap := &model.ResourceSnapshot{
		Local: &model.HostMetrics{
			Host:    "workstation.local",
			Alias:   "local",
			IsLocal: true,
			Verdict: "busy",
			CPUPct:  5,
			MemPct:  10,
		},
		Hosts: []model.HostMetrics{
			{
				Host:    "worker1.local",
				Alias:   "worker1",
				Verdict: "free",
				CPUPct:  40,
				MemPct:  40,
			},
		},
	}

	chosen, _, ok := SelectHost(snap, "auto", model.PriorityCritical, nil, cfg, nil)
	if !ok {
		t.Fatal("expected selection to succeed")
	}
	if chosen != "worker1" {
		t.Fatalf("expected free host worker1 over busy local even with lower score, got %q", chosen)
	}
}

func TestSelectHostBusyAndCriticalOverride(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch-test")
	cfg.Scheduler.AllowBusyForCritical = true
	snap := &model.ResourceSnapshot{
		Local: &model.HostMetrics{
			Host:    "workstation.local",
			Alias:   "local",
			IsLocal: true,
			Verdict: "busy",
			CPUPct:  45,
			MemPct:  50,
		},
	}

	_, reason, ok := SelectHost(snap, "local", model.PriorityNormal, nil, cfg, nil)
	if ok {
		t.Fatal("expected busy host to be rejected for normal priority")
	}
	if !strings.Contains(strings.ToLower(reason), "busy") {
		t.Fatalf("expected busy reason, got %q", reason)
	}

	chosen, _, ok := SelectHost(snap, "local", model.PriorityCritical, nil, cfg, nil)
	if !ok {
		t.Fatal("expected busy host to be allowed for critical priority when AllowBusyForCritical is true")
	}
	if chosen != "local" {
		t.Fatalf("expected local, got %q", chosen)
	}

	cfg.Scheduler.AllowBusyForCritical = false
	_, _, ok = SelectHost(snap, "local", model.PriorityCritical, nil, cfg, nil)
	if ok {
		t.Fatal("expected busy host to be rejected when AllowBusyForCritical is false")
	}
}

func TestSelectHostExplicitHostMatchingAndGating(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch-test")
	snap := &model.ResourceSnapshot{
		Local: &model.HostMetrics{
			Host:    "workstation.local",
			Alias:   "local",
			IsLocal: true,
			Verdict: "free",
			CPUPct:  10,
			MemPct:  20,
		},
		Hosts: []model.HostMetrics{
			{
				Host:    "worker1.local",
				Alias:   "worker1.local",
				RexHost: "worker1-rex.example.ts.net",
				Verdict: "free",
				CPUPct:  15,
				MemPct:  25,
			},
			{
				Host:    "studio.local",
				Alias:   "studio",
				Verdict: "saturated",
				CPUPct:  50,
				MemPct:  50,
				Reason:  "xcodebuild active",
			},
		},
	}

	chosen, _, ok := SelectHost(snap, "WORKER1", model.PriorityNormal, nil, cfg, nil)
	if !ok || chosen != "worker1.local" {
		t.Fatalf("expected prefix match on worker1.local, got ok=%v chosen=%q", ok, chosen)
	}

	chosen, _, ok = SelectHost(snap, "worker1-rex.example.ts.net", model.PriorityNormal, nil, cfg, nil)
	if !ok || chosen != "worker1.local" {
		t.Fatalf("expected rex_host match on worker1.local, got ok=%v chosen=%q", ok, chosen)
	}

	_, reason, ok := SelectHost(snap, "studio", model.PriorityCritical, nil, cfg, nil)
	if ok {
		t.Fatal("expected saturated host to be disallowed even for critical priority")
	}
	if !strings.Contains(reason, "saturated") {
		t.Fatalf("expected saturated in wait reason, got %q", reason)
	}

	_, reason, ok = SelectHost(snap, "missing-host", model.PriorityNormal, nil, cfg, nil)
	if ok {
		t.Fatal("expected unknown requested host to fail")
	}
	if !strings.Contains(reason, "not found") {
		t.Fatalf("expected not found reason, got %q", reason)
	}
}

func TestSelectHostMaxConcurrencyAndThresholds(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch-test")
	cfg.Scheduler.MaxConcurrentPerHost = 2
	cfg.Scheduler.Thresholds.MaxCPUPct = 80
	cfg.Scheduler.Thresholds.MaxMemPct = 85

	snap := &model.ResourceSnapshot{
		Local: &model.HostMetrics{
			Host:    "workstation.local",
			Alias:   "local",
			IsLocal: true,
			Verdict: "free",
			CPUPct:  20,
			MemPct:  30,
		},
		Hosts: []model.HostMetrics{
			{
				Host:    "highcpu.local",
				Alias:   "highcpu",
				Verdict: "free",
				CPUPct:  80,
				MemPct:  30,
			},
			{
				Host:    "highmem.local",
				Alias:   "highmem",
				Verdict: "free",
				CPUPct:  20,
				MemPct:  85,
			},
		},
	}

	_, reason, ok := SelectHost(snap, "highcpu", model.PriorityCritical, nil, cfg, nil)
	if ok || !strings.Contains(reason, "CPU") {
		t.Fatalf("expected CPU threshold block, got ok=%v reason=%q", ok, reason)
	}

	_, reason, ok = SelectHost(snap, "highmem", model.PriorityCritical, nil, cfg, nil)
	if ok || !strings.Contains(reason, "memory") {
		t.Fatalf("expected memory threshold block, got ok=%v reason=%q", ok, reason)
	}

	_, reason, ok = SelectHost(snap, "local", model.PriorityCritical, map[string]int{"local": 2}, cfg, nil)
	if ok || !strings.Contains(reason, "max concurrency") {
		t.Fatalf("expected max concurrency block, got ok=%v reason=%q", ok, reason)
	}

	chosen, _, ok := SelectHost(snap, "auto", model.PriorityNormal, map[string]int{"local": 1}, cfg, map[string]string{"worker1": "host worker1 is down"})
	if !ok || chosen != "local" {
		t.Fatalf("expected local to be selected with 1/2 active, got ok=%v chosen=%q", ok, chosen)
	}

	_, reason, ok = SelectHost(snap, "auto", model.PriorityNormal, map[string]int{"local": 0}, cfg, map[string]string{"local": "host local is not eligible"})
	if ok || !strings.Contains(reason, "not eligible") {
		t.Fatalf("expected eligibleAliases gate to block local, got ok=%v reason=%q", ok, reason)
	}
}

func TestSelectHostUsesPerHostLimits(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch-test")
	cfg.Scheduler.HostLimits = map[string]int{"local": 0, "server": 6}
	snap := &model.ResourceSnapshot{
		Local: &model.HostMetrics{Host: "Mac", IsLocal: true, Verdict: "free"},
		Hosts: []model.HostMetrics{
			{Host: "server.local", Verdict: "free", CPUPct: 20, MemPct: 20},
			{Host: "mini.local", Verdict: "free", CPUPct: 20, MemPct: 20},
		},
	}
	chosen, _, ok := SelectHost(snap, "auto", model.PriorityNormal, map[string]int{"server.local": 2, "mini.local": 2}, cfg, nil)
	if !ok || chosen != "server.local" {
		t.Fatalf("the host with more free slots should win, got ok=%v chosen=%q", ok, chosen)
	}
	if _, reason, ok := SelectHost(snap, "local", model.PriorityCritical, nil, cfg, nil); ok || !strings.Contains(reason, "take no runs") {
		t.Fatalf("a limit of 0 should drain the host, got ok=%v reason=%q", ok, reason)
	}
	if _, reason, ok := SelectHost(snap, "server", model.PriorityNormal, map[string]int{"server": 3, "server.local": 3}, cfg, nil); ok || !strings.Contains(reason, "6/6") {
		t.Fatalf("runs recorded under either host name should count, got ok=%v reason=%q", ok, reason)
	}
}
