package cli

import (
	"context"
	"os"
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
		{boxed, "design.html", true, false, true},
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
