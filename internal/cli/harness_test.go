package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHarnessProfilesLsToggleAddAndRunStart(t *testing.T) {
	fakeHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fakeHome, ".claude-alt"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", fakeHome)

	baseDir := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "demo-app")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner()

	code, out, _ := runCLI(t, baseDir, runner, nil, "project", "add", repoDir)
	if code != 0 {
		t.Fatalf("project add failed (%d): %s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "harness", "ls")
	if code != 0 {
		t.Fatalf("harness ls failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"{name,adapter,binary,installed,enabled,auto_detected,default_model,models,efforts}:",
		"claude,claude,claude,true,true,false,,,",
		"claude-alt,claude,claude,true,true,true,,,",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("harness ls output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "github:77",
		"--harness", "claude-alt",
		"--no-daemon",
	)
	if code != 0 {
		t.Fatalf("run start with home-detected profile failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "  harness: claude-alt") {
		t.Errorf("expected claude-alt harness in run output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "harness", "toggle", "claude-alt", "--disable")
	if code != 0 {
		t.Fatalf("harness toggle --disable failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "  name: claude-alt") || !strings.Contains(out, "  enabled: false") || !strings.Contains(out, "help[") {
		t.Errorf("unexpected harness toggle --disable output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "harness", "ls")
	if code != 0 {
		t.Fatalf("harness ls after disable failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "claude-alt,claude,claude,true,false,true,,,") {
		t.Errorf("expected disabled claude-alt in harness ls:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "github:78",
		"--harness", "claude-alt",
		"--no-daemon",
	)
	if code != 2 {
		t.Fatalf("expected exit 2 when starting disabled harness profile, got %d; out=%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "harness", "toggle", "claude-alt", "--enable", "--json")
	if code != 0 {
		t.Fatalf("harness toggle --enable --json failed (%d): %s", code, out)
	}
	var togglePayload struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.Unmarshal([]byte(out), &togglePayload); err != nil {
		t.Fatalf("unmarshal toggle json: %v\nout=%s", err, out)
	}
	if togglePayload.Name != "claude-alt" || !togglePayload.Enabled {
		t.Fatalf("unexpected toggle json: %+v", togglePayload)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "harness", "toggle", "claude-alt")
	if code != 0 || !strings.Contains(out, "  enabled: false") {
		t.Fatalf("expected bare toggle to flip enabled to false, got code=%d out=%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "harness", "toggle", "claude-alt", "--enable", "--disable")
	if code != 2 || !strings.Contains(out, "error:") {
		t.Fatalf("expected exit 2 combining --enable and --disable, got %d; out=%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"harness", "add", "claude-work",
		"--adapter", "claude",
		"--model", "custom-model-a",
		"--env", "CLAUDE_CONFIG_DIR=~/.claude-work",
		"--env", "EXTRA_FLAG=1",
	)
	if code != 0 {
		t.Fatalf("harness add failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"harness:",
		"  name: claude-work",
		"  adapter: claude",
		"  binary: claude",
		"  default_model: custom-model-a",
		"  enabled: true",
		"env[2]{key,value}:",
		"  CLAUDE_CONFIG_DIR,~/.claude-work",
		"  EXTRA_FLAG,1",
		"help[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("harness add output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"harness", "add", "codex-team",
		"--adapter", "codex",
		"--binary", "/opt/bin/codex",
		"--model", "custom-model-b",
		"--env", "CODEX_HOME=~/.codex-team",
		"--json",
	)
	if code != 0 {
		t.Fatalf("harness add --json failed (%d): %s", code, out)
	}
	var addPayload struct {
		Name         string            `json:"name"`
		Adapter      string            `json:"adapter"`
		Binary       string            `json:"binary"`
		DefaultModel string            `json:"default_model"`
		Enabled      bool              `json:"enabled"`
		Env          map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(out), &addPayload); err != nil {
		t.Fatalf("unmarshal harness add json: %v\nout=%s", err, out)
	}
	if addPayload.Name != "codex-team" || addPayload.Adapter != "codex" || addPayload.Binary != "/opt/bin/codex" || addPayload.DefaultModel != "custom-model-b" || !addPayload.Enabled || addPayload.Env["CODEX_HOME"] != "~/.codex-team" {
		t.Fatalf("unexpected harness add json: %+v", addPayload)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "demo-app",
		"--issue", "github:79",
		"--harness", "claude-work",
		"--no-daemon",
	)
	if code != 0 {
		t.Fatalf("run start with added profile failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "  harness: claude-work") {
		t.Errorf("expected claude-work harness in run output:\n%s", out)
	}

	invalidAddCases := [][]string{
		{"harness", "add", "bad1"},
		{"harness", "add", "bad2", "--adapter", "unknown"},
		{"harness", "add", "bad3", "--adapter", "claude", "--env", "NO_EQUALS"},
	}
	for _, tc := range invalidAddCases {
		code, out, _ = runCLI(t, baseDir, runner, nil, tc...)
		if code != 2 {
			t.Errorf("args %v: expected exit 2, got %d; out=%s", tc, code, out)
		}
		if !strings.Contains(out, "error:") || !strings.Contains(out, "help[") {
			t.Errorf("args %v: expected AXI error+help:\n%s", tc, out)
		}
	}
}
