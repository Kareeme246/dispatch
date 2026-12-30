package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/hosts"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

const joinTestMaster = "7f1f2c9e-0000-4000-8000-000000000001"

func openTestHome(t *testing.T) (string, *config.Config, *store.Store) {
	t.Helper()
	dir := shortBaseDir(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return dir, cfg, st
}

func TestServerJoinReportsEveryProblem(t *testing.T) {
	dir, cfg, st := openTestHome(t)
	t.Setenv("HOME", dir)
	t.Setenv("PATH", os.Getenv("PATH"))
	if _, err := st.CreateRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "own", Project: "app", Status: model.RunParked, WorktreePath: "/wt/1"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(func(c *config.Config) { c.Role, c.PairedMaster = config.RoleServer, "someone-else" }); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner()
	runner.bins["git"], runner.bins["gh"] = "/usr/bin/git", "/usr/local/bin/gh"
	runner.handlers = func(_, name string, args []string) ([]byte, []byte, error) {
		if name == "gh" && args[0] == "auth" {
			return nil, []byte("not logged in"), errors.New("exit 1")
		}
		return nil, nil, nil
	}
	code, out, _ := runCLI(t, dir, runner, nil, "server", "join", "--master", joinTestMaster, "--check", "--json")
	var report joinReport
	if err := json.Unmarshal([]byte(out), &report); code != 0 || err != nil {
		t.Fatalf("join --check failed (%d) %v: %s", code, err, out)
	}
	all := strings.Join(report.Problems, "\n")
	for _, want := range []string{"paired with another master", "1 unfinished or kept run", "gh is not signed in"} {
		if !strings.Contains(all, want) {
			t.Fatalf("problems miss %q: %v", want, report.Problems)
		}
	}
	if report.Socket != cfg.SocketPath() {
		t.Fatalf("unexpected socket %q", report.Socket)
	}
	if entries, _ := filepath.Glob(filepath.Join(dir, "Library", "LaunchAgents", "*")); len(entries) != 0 {
		t.Fatalf("a check must not install anything: %v", entries)
	}
}

func TestServerSetupStopsBeforeChangingAnythingWhenTheHostIsNotReady(t *testing.T) {
	dir, cfg, st := openTestHome(t)
	runner := newFakeRunner()
	var scripts []string
	var closedBlocks []string
	var copied bool
	outputs := map[string]string{}
	uname := map[string]string{"darwin/arm64": "Darwin arm64", "darwin/amd64": "Darwin x86_64", "linux/amd64": "Linux x86_64", "linux/arm64": "Linux aarch64"}[runtime.GOOS+"/"+runtime.GOARCH]
	runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "resource-monitor-axi" {
			return []byte(`{"hosts":[{"host":"worker2.local","verdict":"free"}]}`), nil, nil
		}
		if name != "rex" || len(args) == 0 || args[0] != "-S" {
			return runner.defaultHandle(dir, name, args)
		}
		if len(args) < 3 || args[1] != "worker2" {
			t.Errorf("unexpected rex server args: %v", args)
			return nil, nil, nil
		}
		sub := args[2:]
		switch {
		case len(sub) >= 2 && sub[0] == "session" && sub[1] == "ls":
			return []byte(`{"sessions":[{"session_id":"session:1","label":"dispatch"}]}`), nil, nil
		case len(sub) >= 1 && sub[0] == "run":
			script := sub[len(sub)-1]
			scripts = append(scripts, script)
			var rdir string
			if after, ok := strings.CutPrefix(script, "d='"); ok {
				if end := strings.Index(after, "'"); end > 0 {
					rdir = after[:end]
				}
			}
			switch {
			case strings.Contains(script, "dispatch-probe"):
				outputs[rdir] = "Welcome!\ndispatch-probe " + uname + " /home/me\n"
			case strings.Contains(script, "server join"):
				outputs[rdir] = `{"version":"0.1.0-test","socket":"/home/me/.dispatch/daemon.sock","harnesses":["claude"],"problems":["treehouse is not installed"],"warnings":[]}`
			}
			return []byte("block:test-1\n"), nil, nil
		case len(sub) >= 1 && sub[0] == "cp":
			src, dst := sub[len(sub)-2], sub[len(sub)-1]
			if strings.HasPrefix(src, ":") {
				rdir := strings.TrimPrefix(src, ":")
				if err := os.WriteFile(filepath.Join(dst, "out"), []byte(outputs[rdir]), 0o600); err != nil {
					t.Fatal(err)
				}
			} else if strings.Contains(dst, "/.local/bin/.dispatch.new-") {
				copied = true
			}
			return nil, nil, nil
		case len(sub) >= 2 && sub[0] == "block" && sub[1] == "close":
			closedBlocks = append(closedBlocks, sub[2])
			return nil, nil, nil
		}
		return nil, nil, nil
	}
	startTestDaemon(t, cfg, st, runner)
	code, out, _ := runCLI(t, dir, runner, nil, "server", "setup", "worker2")
	if code == 0 || !strings.Contains(out, "worker2 is not ready: treehouse is not installed") {
		t.Fatalf("expected the problem to be named, got (%d) %s", code, out)
	}
	if !copied {
		t.Fatal("expected binary upload via rex cp")
	}
	if len(closedBlocks) == 0 {
		t.Fatal("expected rex run blocks to be closed")
	}
	joined := strings.Join(scripts, "\n")
	removed := slices.ContainsFunc(scripts, func(script string) bool {
		return strings.Contains(script, "/.local/bin/.dispatch.new-") && !strings.Contains(script, "server join")
	})
	if !removed || strings.Contains(joined, "mv -f") {
		t.Fatalf("the staged binary must be removed and nothing replaced: %v", scripts)
	}
	if saved, _ := config.Load(dir); len(saved.Hosts) != 0 {
		t.Fatalf("a failed setup must not save the host: %+v", saved.Hosts)
	}

	if _, err := st.CreateRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "old", Project: "app", Status: model.RunWorking, AssignedHost: "worker2.local"}); err != nil {
		t.Fatal(err)
	}
	scripts = nil
	code, out, _ = runCLI(t, dir, runner, nil, "server", "setup", "worker2")
	if code == 0 || !strings.Contains(out, "1 active run(s) started by an older dispatch: old") || len(scripts) != 0 {
		t.Fatalf("expected active runs to block setup, got (%d) %s %v", code, out, scripts)
	}
}

func TestServerCommandsNameTheNextStep(t *testing.T) {
	dir, cfg, st := openTestHome(t)
	if err := cfg.Update(func(c *config.Config) {
		c.Hosts = []config.HostConfig{{Alias: "worker1", SSH: "worker1.local"}, {Alias: "server1", SSH: "server1.local", Server: true, Socket: "/home/me/.dispatch/daemon.sock"}}
	}); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner()
	startTestDaemon(t, cfg, st, runner)
	code, out, _ := runCLI(t, dir, runner, nil, "server", "ls")
	if code != 0 || !strings.Contains(out, "worker1,not set up") || !strings.Contains(out, "dispatch server setup worker1") || strings.Contains(out, "0/0") {
		t.Fatalf("unexpected list (%d):\n%s", code, out)
	}
	code, out, _ = runCLI(t, dir, runner, nil, "host", "remove", "server1")
	if code == 0 || !strings.Contains(out, "dispatch server remove server1") {
		t.Fatalf("a server must be removed as one (%d): %s", code, out)
	}
	code, out, _ = runCLI(t, dir, runner, nil, "config", "set", "scheduler.host_limits.server1", "5")
	if code == 0 || !strings.Contains(out, "server1 is") {
		t.Fatalf("the limit belongs to the server (%d): %s", code, out)
	}
	code, out, _ = runCLI(t, dir, runner, nil, "server", "update")
	if code != 2 || !strings.Contains(out, "--all") {
		t.Fatalf("expected a usage error (%d): %s", code, out)
	}
	if err := cfg.Update(func(c *config.Config) { c.Role = config.RoleServer }); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runCLI(t, dir, runner, nil, "run", "start", "--project", "app", "--issue", "github:4")
	if code == 0 || !strings.Contains(out, "start runs on its master") {
		t.Fatalf("a server must not start runs (%d): %s", code, out)
	}
	code, out, _ = runCLI(t, dir, runner, nil, "server", "ls")
	if code == 0 || !strings.Contains(out, "this machine is a server itself") {
		t.Fatalf("expected a refusal on a server (%d): %s", code, out)
	}
}

type ctxAwareRunner struct {
	runFn func(ctx context.Context, name string, args ...string) ([]byte, []byte, error)
}

func (r ctxAwareRunner) Run(ctx context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
	return r.runFn(ctx, name, args...)
}

func (r ctxAwareRunner) LookPath(file string) (string, error) {
	return "/usr/local/bin/" + file, nil
}

func TestRemoteMachineExecRespectsCancelledContext(t *testing.T) {
	t.Run("skips rex cp when ctx cancelled during rex run", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cpCalled := false
		m := &remoteMachine{
			app: &app{runner: ctxAwareRunner{runFn: func(_ context.Context, _ string, args ...string) ([]byte, []byte, error) {
				if len(args) >= 3 && args[2] == "run" {
					cancel()
					return nil, nil, context.Canceled
				}
				if len(args) >= 3 && args[2] == "cp" {
					cpCalled = true
				}
				return nil, nil, nil
			}}},
			alias:   "worker1",
			rexHost: "worker1",
			tmpDir:  "/tmp/dsp-cancel-test",
		}
		_, err := m.exec(ctx, "echo hi")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if cpCalled {
			t.Fatal("expected rex cp not to run after ctx cancellation")
		}
	})

	t.Run("cancels in-flight rex cp when ctx is cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cpStarted := make(chan struct{})
		m := &remoteMachine{
			app: &app{runner: ctxAwareRunner{runFn: func(callCtx context.Context, _ string, args ...string) ([]byte, []byte, error) {
				if len(args) >= 3 && args[2] == "run" {
					return []byte("block:test-2\n"), nil, nil
				}
				if len(args) >= 3 && args[2] == "cp" {
					close(cpStarted)
					select {
					case <-callCtx.Done():
						return nil, nil, callCtx.Err()
					case <-time.After(5 * time.Second):
						return nil, nil, errors.New("cp ctx was not cancelled")
					}
				}
				return nil, nil, nil
			}}},
			alias:   "worker1",
			rexHost: "worker1",
			tmpDir:  "/tmp/dsp-cancel-cp-test",
		}
		go func() {
			<-cpStarted
			cancel()
		}()
		_, err := m.exec(ctx, "echo hi")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from rex cp, got %v", err)
		}
	})
}

func TestServerSetupIdempotentWithMirroredServerRuns(t *testing.T) {
	_, cfg, st := openTestHome(t)
	if err := cfg.Update(func(c *config.Config) {
		c.Hosts = []config.HostConfig{{Alias: "worker1", Transport: "rex", RexHost: "worker1", Server: true}}
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ApplyMirror(store.ServerRef{Alias: "worker1", RexHost: "worker1"}, "epoch-1", model.Run{
		Sandbox:      model.RunSandbox{Provider: model.SandboxNone},
		ID:           "run-srv-1",
		AssignedHost: "local",
		Project:      "alpha",
		Harness:      "claude",
		Status:       model.RunWorking,
	}); err != nil {
		t.Fatal(err)
	}
	a := &app{cfg: cfg, store: st, hosts: hosts.NewManager(cfg, nil, nil, nil, nil)}
	if err := a.refuseActiveRuns("worker1", "worker1"); err != nil {
		t.Fatalf("expected re-running setup on server with mirrored runs to be allowed, got %v", err)
	}

	if _, err := st.CreateRun(model.Run{
		Sandbox:      model.RunSandbox{Provider: model.SandboxNone},
		Harness:      "claude",
		ID:           "run-legacy-1",
		AssignedHost: "worker1",
		Project:      "alpha",
		Status:       model.RunWorking,
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.refuseActiveRuns("worker1", "worker1"); err == nil {
		t.Fatal("expected legacy master-owned active run on worker1 to still be refused")
	}
}

func TestServerJoinReloadsPairingUnderLock(t *testing.T) {
	dir, cfg, _ := openTestHome(t)
	t.Setenv("HOME", dir)
	t.Setenv("PATH", os.Getenv("PATH"))
	otherMaster := "7f1f2c9e-0000-4000-8000-000000000002"

	runner := newFakeRunner()
	runner.bins["git"], runner.bins["gh"] = "/usr/bin/git", "/usr/local/bin/gh"
	runner.handlers = func(_, _ string, _ []string) ([]byte, []byte, error) {
		return nil, nil, nil
	}
	a := &app{opts: Options{Version: "0.1.0-test"}, baseDir: dir, runner: runner}
	if err := a.initRuntime(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.close)

	release, err := cfg.Lock(serverJoinLock, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	type result struct {
		report joinReport
		err    error
	}
	done := make(chan result, 1)
	go func() {
		report, err := a.joinMaster(context.Background(), otherMaster, false)
		done <- result{report: report, err: err}
	}()

	select {
	case res := <-done:
		t.Fatalf("joinMaster finished before lock was released: %+v %v", res.report, res.err)
	case <-time.After(50 * time.Millisecond):
	}

	if err := cfg.Update(func(c *config.Config) { c.Role, c.PairedMaster = config.RoleServer, joinTestMaster }); err != nil {
		t.Fatal(err)
	}
	release()

	res := <-done
	if res.err != nil {
		t.Fatalf("joinMaster returned unexpected error: %v", res.err)
	}
	if !strings.Contains(strings.Join(res.report.Problems, "\n"), "paired with another master") {
		t.Fatalf("expected paired-with-another-master problem, got %v", res.report.Problems)
	}
	saved, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Role != config.RoleServer || saved.PairedMaster != joinTestMaster {
		t.Fatalf("paired master was overwritten: role=%q master=%q", saved.Role, saved.PairedMaster)
	}
}

func TestServerLeaveSerializesAndReloadsUnderLock(t *testing.T) {
	dir, cfg, _ := openTestHome(t)
	otherMaster := "7f1f2c9e-0000-4000-8000-000000000002"
	if err := cfg.Update(func(c *config.Config) { c.Role, c.PairedMaster = config.RoleServer, joinTestMaster }); err != nil {
		t.Fatal(err)
	}

	runner := newFakeRunner()
	runner.handlers = func(_, _ string, _ []string) ([]byte, []byte, error) {
		return nil, nil, nil
	}
	a := &app{opts: Options{Version: "0.1.0-test"}, baseDir: dir, runner: runner}
	if err := a.initRuntime(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.close)

	release, err := cfg.Lock(serverJoinLock, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	done := make(chan error, 1)
	go func() {
		done <- a.leaveMaster(context.Background(), joinTestMaster)
	}()

	select {
	case err := <-done:
		t.Fatalf("leaveMaster finished before lock was released: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	if err := cfg.Update(func(c *config.Config) { c.Role, c.PairedMaster = config.RoleServer, otherMaster }); err != nil {
		t.Fatal(err)
	}
	release()

	err = <-done
	if err == nil || !strings.Contains(err.Error(), "paired with another master") {
		t.Fatalf("expected paired-with-another-master refusal, got %v", err)
	}
	saved, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Role != config.RoleServer || saved.PairedMaster != otherMaster {
		t.Fatalf("config was modified despite newer pairing: role=%q master=%q", saved.Role, saved.PairedMaster)
	}
}
