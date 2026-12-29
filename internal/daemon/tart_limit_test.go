package daemon

import (
	"context"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
)

func TestTartPerProjectOverrideAndFailClosed(t *testing.T) {
	_, st, _, d := setupTestEnv(t, nil)
	global := model.SandboxDocker
	d.sandboxSettings = func() (config.SandboxConfig, error) {
		return config.SandboxConfig{Provider: global}, nil
	}
	for _, p := range []model.Project{
		{Name: "ios-app", Owner: "acme", Repo: "ios-app", GitHost: "github.com", SandboxProvider: model.SandboxTart},
		{Name: "no-box", Owner: "acme", Repo: "no-box", GitHost: "github.com", SandboxProvider: model.SandboxNone},
	} {
		if _, err := st.UpsertProject(p); err != nil {
			t.Fatal(err)
		}
	}

	run, err := d.DispatchRun(context.Background(), model.DispatchRequest{Project: "ios-app", Source: "github", IssueID: "1", Harness: "claude"})
	if err != nil {
		t.Fatalf("expected tart override to succeed: %v", err)
	}
	if run.Sandbox.Provider != model.SandboxTart {
		t.Fatalf("provider = %q, want tart", run.Sandbox.Provider)
	}

	if _, err := d.DispatchRun(context.Background(), model.DispatchRequest{Project: "no-box", Source: "github", IssueID: "2", Harness: "claude"}); err == nil || !strings.Contains(err.Error(), "cannot disable sandboxing") {
		t.Fatalf("expected fail-closed refusal on downgrade to none, got %v", err)
	}

	global = model.SandboxNone
	run2, err := d.DispatchRun(context.Background(), model.DispatchRequest{Project: "ios-app", Source: "github", IssueID: "3", Harness: "claude"})
	if err != nil || run2.Sandbox.Provider != model.SandboxTart {
		t.Fatalf("project tart override with global none got %+v, err=%v", run2.Sandbox, err)
	}
}

func TestTartPerHostVMLimitsLocalOneAndServerTwo(t *testing.T) {
	cfg, _, _, d := setupTestEnv(t, nil)
	cfg.Scheduler.MaxConcurrentPerHost = 4
	cfg.Hosts = []config.HostConfig{{Alias: "pro16", RexHost: "pro16", Server: true}}
	d.sandboxSettings = func() (config.SandboxConfig, error) {
		return config.SandboxConfig{Provider: model.SandboxTart}, nil
	}
	boxes := newFakeSandboxes()
	d.sandboxes.open = func(model.SandboxProvider) (sandbox.Provider, error) {
		return boxes, nil
	}

	snap := &model.ResourceSnapshot{
		Local: &model.HostMetrics{Host: "local", Alias: "local", IsLocal: true, Verdict: "free"},
		Hosts: []model.HostMetrics{
			{Host: "pro16", Alias: "pro16", Verdict: "free"},
		},
	}
	servers := map[string]link.Status{
		"pro16": {
			Alias: "pro16",
			State: link.Ready,
			Server: ipc.ServerState{
				MaxRuns: 4,
				Sandboxes: []model.SandboxStatus{
					{Provider: model.SandboxTart, MaxActive: 2, Harnesses: []model.SandboxHarness{{Name: "claude"}}},
				},
			},
		},
	}

	queuedRun := model.Run{
		ID:            "run-q",
		Harness:       "claude",
		RequestedHost: "auto",
		Sandbox:       model.RunSandbox{Provider: model.SandboxTart},
	}

	activeCounts := map[string]int{"local": 1, "pro16": 0}
	tartCounts := map[string]int{"local": 1, "pro16": 0}
	host, _, ok := d.placeRun(context.Background(), snap, queuedRun, activeCounts, tartCounts, cfg, servers)
	if !ok || host != "pro16" {
		t.Fatalf("with local at 1/1 tart VM, expected overflow to pro16, got host=%q ok=%v", host, ok)
	}

	activeCounts["pro16"] = 2
	tartCounts["pro16"] = 2
	host, reason, ok := d.placeRun(context.Background(), snap, queuedRun, activeCounts, tartCounts, cfg, servers)
	if ok || !strings.Contains(reason, "tart macOS VM limit reached") {
		t.Fatalf("with local 1/1 and pro16 2/2, expected queue wait, got host=%q ok=%v reason=%q", host, ok, reason)
	}
}

func TestServerScheduleSlotsEnforcesTartLimit(t *testing.T) {
	m := newSandboxedMachine(t, func(c *config.Config) {
		c.Role = config.RoleServer
		c.PairedMaster = "master-1"
		c.Scheduler.MaxConcurrentPerHost = 4
		c.Sandbox.Provider = model.SandboxTart
		c.Sandbox.MaxVMs = 2
	})
	origReady := m.ready
	m.ready = func(d *Daemon) {
		origReady(d)
		d.sandboxSettings = func() (config.SandboxConfig, error) {
			return config.SandboxConfig{Provider: model.SandboxTart, MaxVMs: 2}, nil
		}
		d.sandboxes.open = func(model.SandboxProvider) (sandbox.Provider, error) {
			return m.boxes, nil
		}
	}
	m.start()

	m.queue("tart-1", func(r *model.Run) { r.Sandbox.Provider = model.SandboxTart; r.MasterID = "master-1" })
	m.queue("tart-2", func(r *model.Run) { r.Sandbox.Provider = model.SandboxTart; r.MasterID = "master-1" })
	m.queue("tart-3", func(r *model.Run) { r.Sandbox.Provider = model.SandboxTart; r.MasterID = "master-1" })

	m.waitFor("tart-1", model.RunWorking)
	m.waitFor("tart-2", model.RunWorking)
	eventually(t, "third tart run waits on VM limit", func() bool {
		r := m.run("tart-3")
		return r.Status == model.RunQueued && strings.Contains(r.StatusMsg, "tart macOS VM limit reached (2/2)")
	}, func() string {
		r := m.run("tart-3")
		return string(r.Status) + " " + r.StatusMsg
	})
}
