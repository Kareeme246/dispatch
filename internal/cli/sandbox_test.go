package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestTheSandboxSettingNeedsAReadyMachineOrForce(t *testing.T) {
	home := t.TempDir()
	provider := func() model.SandboxProvider {
		saved, err := config.ReadSandbox(home)
		if err != nil {
			t.Fatal(err)
		}
		return saved.Provider
	}
	for _, c := range []struct {
		args []string
		code int
		want model.SandboxProvider
		text string
	}{
		{[]string{"openshell"}, 1, model.SandboxNone, "no machine can start openshell sandboxes"},
		{[]string{"podman"}, 2, model.SandboxNone, "unknown sandbox provider"},
		{[]string{"openshell", "--force"}, 0, model.SandboxOpenShell, "openshell"},
		{[]string{"none"}, 0, model.SandboxNone, "none"},
	} {
		code, out, _ := runCLI(t, home, newFakeRunner(), nil, append([]string{"config", "set", "sandbox.provider"}, c.args...)...)
		if code != c.code || !strings.Contains(out, c.text) || provider() != c.want {
			t.Fatalf("%v: code %d, saved %s\n%s", c.args, code, provider(), out)
		}
	}
}

func TestSandboxSetupNeedsATerminal(t *testing.T) {
	code, out, _ := runCLI(t, t.TempDir(), newFakeRunner(), nil, "sandbox", "setup", "openshell")
	if code != 1 || !strings.Contains(out, "needs a terminal") {
		t.Fatalf("code %d:\n%s", code, out)
	}
}

func TestPagesFromASandboxAreNotOpened(t *testing.T) {
	boxed := model.Run{ID: "run-1", Sandbox: model.RunSandbox{Provider: model.SandboxOpenShell}}
	plain := model.Run{ID: "run-2", Sandbox: model.RunSandbox{Provider: model.SandboxNone}}
	for _, c := range []struct {
		run    model.Run
		file   string
		lavish bool
		opens  bool
		fails  bool
	}{
		{boxed, "design.html", false, false, false},
		{boxed, "design.HTM", false, false, false},
		{boxed, "design.html", true, true, false},
		{boxed, "plan.md", true, false, true},
		{boxed, "plan.md", false, true, false},
		{boxed, "shot.png", false, true, false},
		{boxed, "run.command", false, false, false},
		{boxed, "drawing.svg", false, false, false},
		{plain, "design.html", false, true, false},
		{plain, "design.html", true, true, false},
		{plain, "setup.app", false, false, false},
	} {
		opener, why, err := artifactOpener(c.run, c.file, c.lavish)
		if (opener != "") != c.opens || (err != nil) != c.fails || (why == "") != (c.opens || c.fails) {
			t.Errorf("%s %s lavish=%v: %q %q %v", c.run.ID, c.file, c.lavish, opener, why, err)
		}
	}
}

func TestInspectListsWhatTheSandboxBlocked(t *testing.T) {
	dir := t.TempDir()
	run := model.Run{ID: "run-1", RunDir: dir, Sandbox: model.RunSandbox{Provider: model.SandboxOpenShell}}
	if err := os.WriteFile(filepath.Join(dir, ipc.SandboxBlocked), []byte("example.com\n\x1b]52;c;eA==\x07evil.example\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ipc.BlockedHosts(run), " "); got != "example.com evil.example" {
		t.Fatalf("blocked %q", got)
	}
}

func TestCheckRowsNameEachProblemOnce(t *testing.T) {
	check := ipc.SandboxCheck{Host: "local", Harness: "claude", ID: "tool", OK: true, Message: "openshell 0.1.12"}
	other := check
	other.Harness = "codex"
	if rows := sandboxCheckRows([]ipc.SandboxCheck{check, other}); len(rows) != 1 || rows[0][1] != "claude codex" {
		t.Fatalf("rows %q", rows)
	}
}

func TestUnsavedWorkHintsNameOnlyWhatWorks(t *testing.T) {
	for _, c := range []struct {
		provider   model.SandboxProvider
		status     model.RunStatus
		want, lack string
	}{
		{model.SandboxNone, model.RunParked, "--save-progress", "run shell"},
		{model.SandboxOpenShell, model.RunParked, "run shell run-1", "--save-progress"},
		{model.SandboxOpenShell, model.RunWorking, "run suspend run-1", "run shell"},
	} {
		hints := strings.Join(unsavedWorkHints(model.Run{ID: "run-1", Status: c.status, Sandbox: model.RunSandbox{Provider: c.provider}}), "\n")
		if !strings.Contains(hints, c.want) || strings.Contains(hints, c.lack) || !strings.Contains(hints, "--force") {
			t.Fatalf("%s %s:\n%s", c.provider, c.status, hints)
		}
	}
}

func TestShellRefusesARunWithoutASandbox(t *testing.T) {
	a := &app{baseDir: t.TempDir()}
	if err := a.initRuntime(); err != nil {
		t.Fatal(err)
	}
	defer a.close()
	if err := a.runShell(context.Background(), "run-1"); err == nil || !strings.Contains(err.Error(), "daemon is not running") {
		t.Fatalf("without a daemon: %v", err)
	}
}

func TestCommandsOnAServerKeepTheAgentKeysHere(t *testing.T) {
	home := t.TempDir()
	cfg := config.DefaultConfig(home)
	cfg.Hosts = []config.HostConfig{{Alias: "server1", SSH: "dev@server1.local", RexHost: "server1", Server: true}, {Alias: "worker1", RexHost: "worker1"}}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	var ran []string
	attach := func(_ context.Context, argv []string) error { ran = argv; return nil }
	run := func(args ...string) (int, string) {
		var out bytes.Buffer
		code := Execute(args, Options{
			BaseDir: home, Runner: newFakeRunner(), Stdout: &out, Stderr: &out, Attach: attach, IsInteractive: func() bool { return true },
		})
		return code, out.String()
	}
	if code, out := run("sandbox", "setup", "openshell", "--host", "server1", "--agent", "claude"); code != 0 {
		t.Fatalf("code %d:\n%s", code, out)
	}
	line := strings.Join(ran, " ")
	for _, want := range []string{"ssh -t -o ForwardAgent=no", "-- ", "server1", ".local/bin/dispatch", "sandbox", "--agent"} {
		if !strings.Contains(line, want) {
			t.Fatalf("no %q in %s", want, line)
		}
	}
	if code, out := run("sandbox", "setup", "openshell", "--host", "server1", "--rebuild-images"); code != 0 || !strings.Contains(strings.Join(ran, " "), "--rebuild-images") || strings.Contains(strings.Join(ran, " "), "--replace-credentials") {
		t.Fatalf("code %d, ran %q:\n%s", code, ran, out)
	}
	ran = nil
	if code, out := run("sandbox", "setup", "openshell", "--host", "worker1"); code != 1 || ran != nil || !strings.Contains(out, "dispatch server setup worker1") {
		t.Fatalf("code %d, ran %q:\n%s", code, ran, out)
	}
	hostile := serverCommand("server1", []string{"run", "shell", "x'; touch /tmp/pwned; '"})
	out, err := exec.Command("sh", "-c", "HOME=/nonexistent; "+strings.Replace(hostile[len(hostile)-1], `exec "$HOME/.local/bin/dispatch"`, "printf %s,", 1)).Output()
	if err != nil || string(out) != "run,shell,x'; touch /tmp/pwned; '," {
		t.Fatalf("the shell saw %q, %v", out, err)
	}
}
