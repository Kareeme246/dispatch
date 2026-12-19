package config

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestLinearKeyPrecedenceAndPrivacy(t *testing.T) {
	cfg := DefaultConfig(t.TempDir())
	t.Setenv(LinearAPIKeyEnv, "")
	if key, origin := cfg.LinearAPIKey(); key != "" || origin != "" {
		t.Fatalf("expected no key, got %q from %q", key, origin)
	}
	cfg.Linear.APIKey = " from-file "
	if key, origin := cfg.LinearAPIKey(); key != "from-file" || origin != "linear.api_key" {
		t.Fatalf("expected the config key, got %q from %q", key, origin)
	}
	t.Setenv(LinearAPIKeyEnv, "from-env")
	if key, origin := cfg.LinearAPIKey(); key != "from-env" || origin != LinearAPIKeyEnv {
		t.Fatalf("expected the environment to win, got %q from %q", key, origin)
	}

	cfg.Connectors = map[string]ConnectorConfig{"tracker": {Command: "/bin/true", Env: map[string]string{"TOKEN": "s3cret"}}}
	out, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "from-file") || strings.Contains(string(out), "s3cret") {
		t.Fatalf("secrets must not appear in JSON output: %s", out)
	}

	if err := os.WriteFile(cfg.ConfigPath(), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	info, err := os.Stat(cfg.ConfigPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected config.yaml to be tightened to 0600, got %v %v", info.Mode().Perm(), err)
	}
	loaded, err := Load(cfg.BaseDir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.Linear.APIKey != " from-file " || loaded.Connectors["tracker"].Env["TOKEN"] != "s3cret" {
		t.Fatalf("expected settings to round-trip through config.yaml, got %+v", loaded.Linear)
	}
}

func TestConnectorTimeoutAndNames(t *testing.T) {
	if d := (ConnectorConfig{}).TimeoutDuration(); d.Seconds() != 30 {
		t.Fatalf("expected a 30s default, got %s", d)
	}
	if d := (ConnectorConfig{Timeout: "nonsense"}).TimeoutDuration(); d.Seconds() != 30 {
		t.Fatalf("expected the default for an invalid timeout, got %s", d)
	}
	dst := DefaultConfig(t.TempDir())
	mergeConfig(dst, &Config{Connectors: map[string]ConnectorConfig{" Tracker ": {Command: "x"}}})
	if _, ok := dst.Connectors["tracker"]; !ok {
		t.Fatalf("expected connector names to be normalized, got %v", dst.Connectors)
	}
}
