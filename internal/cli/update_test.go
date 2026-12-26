package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/tools"
)

func runUpdateCLI(t *testing.T, opts Options, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	opts.Stdout = &stdout
	opts.Stderr = &stderr
	if opts.Version == "" {
		opts.Version = "0.2.0"
	}
	if opts.Commit == "" {
		opts.Commit = "abc1234"
	}
	if opts.Date == "" {
		opts.Date = "2026-12-20T00:00:00Z"
	}
	code := Execute(args, opts)
	return code, stdout.String(), stderr.String()
}

func TestUpdateCommandInstallMethods(t *testing.T) {
	t.Run("homebrew check and update print brew upgrade without mutating", func(t *testing.T) {
		baseDir := t.TempDir()
		runner := newFakeRunner()
		runner.bins["gh"] = "/opt/homebrew/bin/gh"
		runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
			if name == "gh" && len(args) >= 2 && args[0] == "api" {
				return []byte("v0.4.0\n"), nil, nil
			}
			return runner.defaultHandle(dir, name, args)
		}
		detect := func(ver string) tools.DetectOptions {
			return tools.DetectOptions{
				ExePath:        "/opt/homebrew/bin/dispatch",
				ResolvedPath:   "/opt/homebrew/Cellar/dispatch/0.2.0/bin/dispatch",
				CurrentVersion: ver,
			}
		}

		code, out, _ := runUpdateCLI(t, Options{BaseDir: baseDir, Runner: runner, Version: "0.2.0", DetectInstall: detect}, "update", "--check")
		if code != 0 {
			t.Fatalf("update --check failed (%d): %s", code, out)
		}
		for _, want := range []string{
			"install_method: homebrew",
			"can_self_update: false",
			"update_command: brew upgrade dispatch",
			"Run 'brew upgrade dispatch' to update dispatch",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in:\n%s", want, out)
			}
		}

		code, out, _ = runUpdateCLI(t, Options{BaseDir: baseDir, Runner: runner, Version: "0.2.0", DetectInstall: detect}, "update", "--json")
		if code != 0 {
			t.Fatalf("update --json failed (%d): %s", code, out)
		}
		var res tools.SelfUpdateResult
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("unmarshal update json: %v\nout=%s", err, out)
		}
		if res.Updated || res.CanSelfUpdate || res.InstallMethod != tools.InstallMethodHomebrew || res.UpdateCommand != tools.HomebrewUpgradeCmd {
			t.Fatalf("unexpected homebrew update result: %+v", res)
		}
		if _, ok := tools.ReadUpdateCache(filepath.Join(baseDir, "update-check.json")); !ok {
			t.Fatal("expected update-check.json populated by dispatch update")
		}
	})

	t.Run("go-install updates via go install directly", func(t *testing.T) {
		baseDir := t.TempDir()
		runner := newFakeRunner()
		runner.bins["gh"] = "/usr/local/bin/gh"
		runner.bins["go"] = "/usr/local/bin/go"
		runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
			if name == "gh" && len(args) >= 2 && args[0] == "api" {
				return []byte("v0.4.0\n"), nil, nil
			}
			if name == "env" && slices.Contains(args, "GOBIN=/Users/alice/go/bin") && slices.Contains(args, "install") {
				return []byte("go install ok\n"), nil, nil
			}
			return runner.defaultHandle(dir, name, args)
		}
		detect := func(ver string) tools.DetectOptions {
			return tools.DetectOptions{
				ExePath:        "/Users/alice/go/bin/dispatch",
				ResolvedPath:   "/Users/alice/go/bin/dispatch",
				HomeDir:        "/Users/alice",
				CurrentVersion: ver,
				HasGo:          true,
				DirWritable:    func(string) bool { return true },
				PathExists:     func(string) bool { return false },
			}
		}

		code, out, _ := runUpdateCLI(t, Options{BaseDir: baseDir, Runner: runner, Version: "0.2.0", DetectInstall: detect}, "update")
		if code != 0 {
			t.Fatalf("update failed (%d): %s", code, out)
		}
		for _, want := range []string{
			"install_method: go-install",
			"updated: true",
			"method: go-install",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in:\n%s", want, out)
			}
		}
	})
}

func TestPassiveCachedUpdateNoticesAndConfigToggle(t *testing.T) {
	t.Setenv(config.NoUpdateCheckEnv, "")
	baseDir := t.TempDir()
	runner := newFakeRunner()
	cachePath := filepath.Join(baseDir, "update-check.json")
	if err := tools.WriteUpdateCache(cachePath, tools.UpdateCache{
		CheckedAt:     time.Now().UTC(),
		LatestVersion: "v0.9.0",
	}); err != nil {
		t.Fatal(err)
	}
	detect := func(ver string) tools.DetectOptions {
		return tools.DetectOptions{
			ExePath:        "/opt/homebrew/bin/dispatch",
			ResolvedPath:   "/opt/homebrew/Cellar/dispatch/0.2.0/bin/dispatch",
			CurrentVersion: ver,
		}
	}

	code, out, _ := runUpdateCLI(t, Options{BaseDir: baseDir, Runner: runner, Version: "0.2.0", DetectInstall: detect}, "version")
	if code != 0 {
		t.Fatalf("version failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"install_method: homebrew",
		"latest_version: v0.9.0",
		"update_available: true",
		"update_command: brew upgrade dispatch",
		"Update available: dispatch v0.9.0 (current 0.2.0) - run 'brew upgrade dispatch'",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("version output missing %q:\n%s", want, out)
		}
	}

	code, out, _ = runUpdateCLI(t, Options{BaseDir: baseDir, Runner: runner, Version: "0.2.0", DetectInstall: detect}, "status")
	if code != 0 {
		t.Fatalf("status failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "Update available: dispatch v0.9.0 (current 0.2.0) - run 'brew upgrade dispatch'") {
		t.Errorf("status output missing cached update hint:\n%s", out)
	}

	code, out, _ = runUpdateCLI(t, Options{BaseDir: baseDir, Runner: runner, Version: "0.2.0", DetectInstall: detect}, "status", "--json")
	if code != 0 {
		t.Fatalf("status --json failed (%d): %s", code, out)
	}
	var home homePayload
	if err := json.Unmarshal([]byte(out), &home); err != nil {
		t.Fatalf("unmarshal status json: %v", err)
	}
	if home.Update == nil || !home.Update.UpdateAvail || home.Update.LatestVersion != "v0.9.0" {
		t.Fatalf("expected Update in status --json, got %+v", home.Update)
	}

	code, out, _ = runUpdateCLI(t, Options{BaseDir: baseDir, Runner: runner, Version: "0.2.0", DetectInstall: detect}, "doctor")
	if code != 0 {
		t.Fatalf("doctor failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "Update available: dispatch v0.9.0") {
		t.Errorf("doctor output missing cached update hint:\n%s", out)
	}

	code, out, _ = runUpdateCLI(t, Options{BaseDir: baseDir, Runner: runner, Version: "0.2.0", DetectInstall: detect}, "config", "set", "updates.check", "false")
	if code != 0 || !strings.Contains(out, "value: false") {
		t.Fatalf("config set updates.check false failed (%d): %s", code, out)
	}

	code, out, _ = runUpdateCLI(t, Options{BaseDir: baseDir, Runner: runner, Version: "0.2.0", DetectInstall: detect}, "config", "show")
	if code != 0 || !strings.Contains(out, "updates.check: false") {
		t.Fatalf("config show missing updates.check=false (%d): %s", code, out)
	}

	code, out, _ = runUpdateCLI(t, Options{BaseDir: baseDir, Runner: runner, Version: "0.2.0", DetectInstall: detect}, "version")
	if code != 0 {
		t.Fatalf("version failed (%d): %s", code, out)
	}
	if strings.Contains(out, "update_available") {
		t.Fatalf("expected update notice suppressed when updates.check=false:\n%s", out)
	}

	code, out, _ = runUpdateCLI(t, Options{BaseDir: baseDir, Runner: runner, Version: "0.2.0", DetectInstall: detect}, "status")
	if code != 0 {
		t.Fatalf("status failed (%d): %s", code, out)
	}
	if strings.Contains(out, "Update available:") {
		t.Fatalf("expected status update hint suppressed when updates.check=false:\n%s", out)
	}

	code, _, _ = runUpdateCLI(t, Options{BaseDir: baseDir, Runner: runner, Version: "0.2.0", DetectInstall: detect}, "config", "set", "updates.check", "true")
	if code != 0 {
		t.Fatalf("config set updates.check true failed (%d)", code)
	}
	t.Setenv(config.NoUpdateCheckEnv, "1")
	code, out, _ = runUpdateCLI(t, Options{BaseDir: baseDir, Runner: runner, Version: "0.2.0", DetectInstall: detect}, "version")
	if code != 0 || strings.Contains(out, "update_available") {
		t.Fatalf("expected DISPATCH_NO_UPDATE_CHECK=1 to suppress notice:\n%s", out)
	}
}

func TestSelfUpdateCommand(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()
	runner.bins["gh"] = "/usr/local/bin/gh"
	runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "gh" && len(args) >= 2 && args[0] == "api" {
			return []byte("v0.2.0\n"), nil, nil
		}
		if name == "curl" {
			return []byte("#!/bin/sh\n"), nil, nil
		}
		if name == "env" && slices.Contains(args, "DISPATCH_VERSION=v0.2.0") {
			return []byte("installed dispatch v0.2.0\n"), nil, nil
		}
		return runner.defaultHandle(dir, name, args)
	}

	opts := Options{BaseDir: baseDir, Runner: runner, Version: "0.1.0-test", DetectInstall: func(ver string) tools.DetectOptions {
		return tools.DetectOptions{
			ExePath:        "/Users/alice/.local/bin/dispatch",
			HomeDir:        "/Users/alice",
			CurrentVersion: ver,
			DirWritable:    func(string) bool { return true },
			PathExists:     func(string) bool { return false },
		}
	}}

	code, out, _ := runUpdateCLI(t, opts, "update", "--check")
	if code != 0 {
		t.Fatalf("update --check failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"current_version: 0.1.0-test",
		"latest_version: v0.2.0",
		"update_available: true",
		"updated: false",
		"help[",
		"Run 'dispatch update' to install the latest dispatch release",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("update --check output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runUpdateCLI(t, opts, "update", "--check", "--json")
	if code != 0 {
		t.Fatalf("update --check --json failed (%d): %s", code, out)
	}
	var checkRes tools.SelfUpdateResult
	if err := json.Unmarshal([]byte(out), &checkRes); err != nil {
		t.Fatalf("unmarshal update --check json: %v\nout=%s", err, out)
	}
	if checkRes.CurrentVersion != "0.1.0-test" || checkRes.LatestVersion != "v0.2.0" || !checkRes.UpdateAvail || checkRes.Updated {
		t.Fatalf("unexpected update --check json: %+v", checkRes)
	}

	cfg, err := config.Load(baseDir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	d := daemon.New(cfg, st, runner)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- d.Start(ctx)
	}()

	client := ipc.NewClient(cfg.SocketPath())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if client.Ping(ctx) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !client.Ping(ctx) {
		t.Fatalf("in-process daemon did not start listening")
	}

	code, out, _ = runUpdateCLI(t, opts, "update")
	if code != 0 {
		t.Fatalf("update failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"current_version: 0.1.0-test",
		"latest_version: v0.2.0",
		"update_available: true",
		"updated: true",
		"method: release-installer",
		"output: installed dispatch v0.2.0",
		"help[",
		"Run 'dispatch daemon stop && dispatch daemon start' to restart the daemon with the new binary",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("update output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runUpdateCLI(t, opts, "update", "--json")
	if code != 0 {
		t.Fatalf("update --json failed (%d): %s", code, out)
	}
	var updRes tools.SelfUpdateResult
	if err := json.Unmarshal([]byte(out), &updRes); err != nil {
		t.Fatalf("unmarshal update json: %v\nout=%s", err, out)
	}
	if !updRes.Updated || updRes.Method != "release-installer" || updRes.LatestVersion != "v0.2.0" {
		t.Fatalf("unexpected update json: %+v", updRes)
	}

	code, out, _ = runUpdateCLI(t, opts, "daemon", "stop")
	if code != 0 {
		t.Fatalf("daemon stop failed (%d): %s", code, out)
	}
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("daemon exited with error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for daemon stop")
	}
}
