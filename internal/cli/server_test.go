package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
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
	uname := map[string]string{"darwin/arm64": "Darwin arm64", "darwin/amd64": "Darwin x86_64", "linux/amd64": "Linux x86_64", "linux/arm64": "Linux aarch64"}[runtime.GOOS+"/"+runtime.GOARCH]
	runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
		if name != "ssh" && (name != "sh" || !strings.Contains(strings.Join(args, " "), "exec ssh")) {
			if name == "resource-monitor-axi" {
				return []byte(`{"hosts":[{"host":"worker2.local","verdict":"free"}]}`), nil, nil
			}
			return runner.defaultHandle(dir, name, args)
		}
		script := args[len(args)-1]
		if args[len(args)-2] != "worker2.local" {
			t.Errorf("unexpected ssh target in %v", args)
		}
		scripts = append(scripts, script)
		switch {
		case strings.Contains(script, "dispatch-probe"):
			return []byte("Welcome!\ndispatch-probe " + uname + " /home/me\n"), nil, nil
		case strings.Contains(script, "server join"):
			return []byte(`{"version":"0.1.0-test","socket":"/home/me/.dispatch/daemon.sock","harnesses":["claude"],"problems":["treehouse is not installed"],"warnings":[]}`), nil, nil
		}
		return nil, nil, nil
	}
	startTestDaemon(t, cfg, st, runner)
	code, out, _ := runCLI(t, dir, runner, nil, "server", "setup", "worker2")
	if code == 0 || !strings.Contains(out, "worker2 is not ready: treehouse is not installed") {
		t.Fatalf("expected the problem to be named, got (%d) %s", code, out)
	}
	last := scripts[len(scripts)-1]
	if !strings.Contains(last, "rm -f") || strings.Contains(strings.Join(scripts, "\n"), "mv -f") {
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
	code, out, _ = runCLI(t, dir, runner, nil, "run", "start", "--project", "app", "--issue", "4")
	if code == 0 || !strings.Contains(out, "start runs on its master") {
		t.Fatalf("a server must not start runs (%d): %s", code, out)
	}
	code, out, _ = runCLI(t, dir, runner, nil, "server", "ls")
	if code == 0 || !strings.Contains(out, "this machine is a server itself") {
		t.Fatalf("expected a refusal on a server (%d): %s", code, out)
	}
}
