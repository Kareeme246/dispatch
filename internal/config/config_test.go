package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadAndMergeHarnessAdapterAndEnv(t *testing.T) {
	dir := t.TempDir()
	raw := `
harnesses:
  claude:
    env:
      CLAUDE_EXTRA: "1"
  claude-work:
    adapter: claude
    binary: claude
    default_model: custom-model-a
    models:
      - custom-model-a
      - custom-model-b
    efforts:
      - low
      - high
    env:
      CLAUDE_CONFIG_DIR: ~/.claude-work
    disabled: false
`
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(raw), 0o644); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}

	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}

	sec, ok := cfg.Harnesses["claude-work"]
	if !ok {
		t.Fatalf("expected claude-work profile in loaded config")
	}
	if sec.Adapter != "claude" {
		t.Errorf("got adapter %q, want claude", sec.Adapter)
	}
	if sec.Binary != "claude" {
		t.Errorf("got binary %q, want claude", sec.Binary)
	}
	if sec.DefaultModel != "custom-model-a" {
		t.Errorf("got default model %q, want custom-model-a", sec.DefaultModel)
	}
	if !reflect.DeepEqual(sec.Env, map[string]string{"CLAUDE_CONFIG_DIR": "~/.claude-work"}) {
		t.Errorf("got env %#v, want CLAUDE_CONFIG_DIR", sec.Env)
	}

	baseClaude := cfg.Harnesses["claude"]
	if baseClaude.Binary != "claude" || baseClaude.DefaultModel != "" || len(baseClaude.Models) != 0 {
		t.Errorf("expected default claude without hardcoded models, got %+v", baseClaude)
	}
	if baseClaude.Env["CLAUDE_EXTRA"] != "1" {
		t.Errorf("expected claude env merged, got %#v", baseClaude.Env)
	}

	for _, name := range []string{"claude", "agy", "codex", "pi", "opencode"} {
		hc, exists := cfg.Harnesses[name]
		if !exists {
			t.Fatalf("missing default harness %q", name)
		}
		if hc.DefaultModel != "" {
			t.Errorf("%s DefaultModel = %q, want empty", name, hc.DefaultModel)
		}
		if len(hc.Models) != 0 {
			t.Errorf("%s Models = %#v, want empty", name, hc.Models)
		}
		if hc.Binary == "" || len(hc.Efforts) == 0 {
			t.Errorf("%s missing Binary or Efforts: %+v", name, hc)
		}
	}

	if err := cfg.Save(); err != nil {
		t.Fatalf("Save error: %v", err)
	}

	reloaded, err := Load(dir)
	if err != nil {
		t.Fatalf("reload error: %v", err)
	}
	if !reflect.DeepEqual(reloaded.Harnesses["claude-work"], sec) {
		t.Errorf("round-trip mismatch:\ngot:  %+v\nwant: %+v", reloaded.Harnesses["claude-work"], sec)
	}
}

func TestSplitReviewBlockConfigPersistence(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("initial load: %v", err)
	}
	if cfg.Hooks.SplitReviewBlock {
		t.Fatalf("expected SplitReviewBlock default false")
	}

	cfg.Hooks.SplitReviewBlock = true
	if err := cfg.Save(); err != nil {
		t.Fatalf("save enabled: %v", err)
	}
	reloaded, err := Load(dir)
	if err != nil {
		t.Fatalf("reload enabled: %v", err)
	}
	if !reloaded.Hooks.SplitReviewBlock {
		t.Fatalf("expected SplitReviewBlock true after reload")
	}

	reloaded.Hooks.SplitReviewBlock = false
	if err := reloaded.Save(); err != nil {
		t.Fatalf("save disabled: %v", err)
	}
	reloaded2, err := Load(dir)
	if err != nil {
		t.Fatalf("reload disabled: %v", err)
	}
	if reloaded2.Hooks.SplitReviewBlock {
		t.Fatalf("expected SplitReviewBlock false after disabling")
	}
}
