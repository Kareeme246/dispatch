package hosts

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

type fakeRunner struct {
	calls [][]string
	fn    func(name string, args []string) ([]byte, []byte, error)
}

func (f *fakeRunner) Run(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
	call := append([]string{name}, args...)
	f.calls = append(f.calls, call)
	if f.fn != nil {
		return f.fn(name, args)
	}
	return nil, nil, nil
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	return "/usr/local/bin/" + file, nil
}

func TestRegisterHostRexOnlyAndWorkerReadiness(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.DefaultConfig(t.TempDir())
	runner := &fakeRunner{
		fn: func(name string, args []string) ([]byte, []byte, error) {
			if name == "ssh" {
				joined := strings.Join(args, " ")
				if strings.Contains(joined, "treehouse=1") {
					return []byte("ok\ntreehouse=1\nrex=1\ngh-axi=1\nlavish-axi=1\nno-mistakes=1\n"), nil, nil
				}
				return []byte("claude=1\nagy=1\ncodex=0\npi=0\nopencode=0\n"), nil, nil
			}
			return []byte("{}"), nil, nil
		},
	}
	mgr := NewManager(cfg, runner, nil, nil, nil)
	res, err := mgr.Register(context.Background(), RegisterRequest{
		Alias:        "worker1",
		Address:      "worker1.local",
		User:         "dev",
		ProjectsRoot: "~/projects",
		AddMonitor:   true,
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if !res.Reachable || !res.TreehouseInstalled || !res.RexInstalled || !res.RexRegistered || !res.MonitorAdded {
		t.Fatalf("unexpected register result: %+v", res)
	}
	if !res.GHAxiInstalled || !res.LavishInstalled || !res.NoMistakesInstalled {
		t.Fatalf("expected worker readiness tools detected: %+v", res)
	}
	if len(res.Harnesses) != 2 {
		t.Fatalf("expected 2 harnesses, got %v", res.Harnesses)
	}

	foundRexAdd := false
	for _, call := range runner.calls {
		if len(call) == 5 && call[0] == "rex" && call[1] == "hosts" && call[2] == "add" && call[3] == "worker1" && call[4] == "ssh://dev@worker1.local" {
			foundRexAdd = true
		}
	}
	if !foundRexAdd {
		t.Fatalf("expected rex hosts add worker1 ssh://dev@worker1.local, calls=%v", runner.calls)
	}

	reloaded, err := config.Load(cfg.BaseDir)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if len(reloaded.Hosts) != 1 || reloaded.Hosts[0].Alias != "worker1" || reloaded.Hosts[0].Transport != "rex" {
		t.Fatalf("unexpected saved hosts: %+v", reloaded.Hosts)
	}
}

func TestRegisterHostRexHTTPSAndFailureRejection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.DefaultConfig(t.TempDir())
	runner := &fakeRunner{
		fn: func(name string, args []string) ([]byte, []byte, error) {
			if name == "rex" && len(args) >= 2 && args[0] == "hosts" && args[1] == "add" {
				return nil, []byte("connection refused"), errors.New("exit 1")
			}
			return nil, nil, nil
		},
	}
	mgr := NewManager(cfg, runner, nil, nil, nil)

	_, err := mgr.Register(context.Background(), RegisterRequest{
		Alias:       "broken",
		RexEndpoint: "https://broken-rex.ts.net",
		SkipProbe:   true,
	})
	if err == nil || !strings.Contains(err.Error(), "rex hosts add failed") {
		t.Fatalf("expected clear error when rex hosts add fails, got %v", err)
	}
	if len(cfg.Hosts) != 0 {
		t.Fatalf("expected failed registration not to save host, got %+v", cfg.Hosts)
	}

	if _, err := mgr.Register(context.Background(), RegisterRequest{
		Alias:     "badtransport",
		Transport: "ssh",
		Address:   "worker1.local",
	}); err == nil {
		t.Fatalf("expected error for non-rex transport")
	}

	okRunner := &fakeRunner{}
	okMgr := NewManager(cfg, okRunner, nil, nil, nil)
	res, err := okMgr.Register(context.Background(), RegisterRequest{
		Alias:       "studio",
		RexEndpoint: "https://studio-rex.ts.net",
		SkipProbe:   true,
	})
	if err != nil {
		t.Fatalf("expected https rex endpoint registration to succeed: %v", err)
	}
	if !res.RexRegistered || res.Host.Transport != "rex" || res.Host.ResourceHost != "studio-rex.ts.net" {
		t.Fatalf("unexpected https register result: %+v", res)
	}
}

func TestListAllMergesLocalResourceAndRexHosts(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	cfg.Hosts = []config.HostConfig{
		{Alias: "worker1", Transport: "rex", SSH: "worker1.local", RexHost: "worker1", ResourceHost: "worker1.local"},
	}
	runner := &fakeRunner{
		fn: func(name string, args []string) ([]byte, []byte, error) {
			if name == "rex" && len(args) > 0 && args[0] == "hosts" {
				return []byte(`{"hosts":[{"host":{"id":"h1","label":"worker1","endpoints":["https://worker1-rex.example.ts.net"]}}]}`), nil, nil
			}
			return nil, nil, nil
		},
	}
	mgr := NewManager(cfg, runner, nil, nil, nil)
	snap := &model.ResourceSnapshot{
		Local: &model.HostMetrics{Host: "workstation.local", Verdict: "free", CPUPct: 20, MemPct: 45},
		Hosts: []model.HostMetrics{{Host: "worker1.local", Verdict: "free", CPUPct: 5, MemPct: 30}},
	}
	all := mgr.ListAll(context.Background(), snap, map[string]int{"worker1.local": 2})
	if len(all) != 2 {
		t.Fatalf("expected 2 hosts, got %d: %+v", len(all), all)
	}
	if all[1].Alias != "worker1" || all[1].ActiveRuns != 2 || all[1].CPUPct != 5 {
		t.Fatalf("unexpected merged host: %+v", all[1])
	}
}

func TestRegisterHostIdempotentAlreadyExists(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.DefaultConfig(t.TempDir())

	errMsg := "Error: host alias \"worker1\" already exists"
	runner := &fakeRunner{
		fn: func(name string, args []string) ([]byte, []byte, error) {
			if name == "rex" && len(args) >= 2 && args[0] == "hosts" && args[1] == "add" {
				return nil, []byte(errMsg), errors.New("exit 1")
			}
			return nil, nil, nil
		},
	}
	mgr := NewManager(cfg, runner, nil, nil, nil)

	res, err := mgr.Register(context.Background(), RegisterRequest{
		Alias:       "worker1",
		RexEndpoint: "ssh://dev@worker1.local",
		SkipProbe:   true,
	})
	if err != nil {
		t.Fatalf("expected already-exists registration to succeed idempotently, got %v", err)
	}
	if !res.RexRegistered || !res.RexInstalled {
		t.Fatalf("expected RexRegistered=true on already-exists error, got %+v", res)
	}

	errMsg = "duplicate host entry"
	res2, err := mgr.Register(context.Background(), RegisterRequest{
		Alias:       "worker1",
		RexEndpoint: "ssh://dev@worker1.local",
		SkipProbe:   true,
	})
	if err != nil {
		t.Fatalf("expected duplicate registration to succeed idempotently, got %v", err)
	}
	if !res2.RexRegistered {
		t.Fatalf("expected RexRegistered=true on duplicate error, got %+v", res2)
	}
	if len(cfg.Hosts) != 1 || cfg.Hosts[0].Alias != "worker1" {
		t.Fatalf("expected exactly 1 upserted host config, got %+v", cfg.Hosts)
	}
}
