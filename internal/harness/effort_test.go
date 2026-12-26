package harness

import (
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
)

func TestEffortSelectable(t *testing.T) {
	listed := []string{"gemini-4-neon", "gemini-4-neon-high", "gemini-pro-orchestrator", "gemini-pro-orchestrator-neon"}
	tests := []struct {
		name, adapter, defaultModel, model string
		want                               bool
	}{
		{"agy harness default", "agy", "", "", true},
		{"agy configured default pins effort", "agy", "gemini-4-neon-high", "", false},
		{"agy literal default falls back to configured", "agy", "gemini-4-neon-high", "default", false},
		{"agy suffixed model", "agy", "", "gemini-4-neon-high", false},
		{"agy custom suffixed model", "agy", "", "gemini-9-max", false},
		{"agy listed family with effort variants", "agy", "", "gemini-4-neon", true},
		{"agy listed model without effort", "agy", "", "gemini-pro-orchestrator", false},
		{"agy unknown custom model", "agy", "", "gemini-9", true},
		{"other adapters keep effort", "codex", "", "gpt-5-codex-high", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := HarnessInfo{Name: "profile", Adapter: tt.adapter, DefaultModel: tt.defaultModel}
			if got := info.EffortSelectable(tt.model, listed); got != tt.want {
				t.Fatalf("EffortSelectable(%q) = %v, want %v", tt.model, got, tt.want)
			}
		})
	}
}

func TestResolveModelEffort(t *testing.T) {
	tests := []struct {
		name, harness         string
		hc                    config.HarnessConfig
		model, effort         string
		wantModel, wantEffort string
		wantErr               bool
	}{
		{name: "conflict", harness: "agy", model: "gemini-4-neon-high", effort: "low", wantErr: true},
		{name: "conflict through profile default", harness: "work", hc: config.HarnessConfig{Adapter: "agy", DefaultModel: "gemini-4-neon-high"}, effort: "low", wantErr: true},
		{name: "matching effort", harness: "agy", model: "gemini-4-neon-high", effort: "high", wantModel: "gemini-4-neon-high", wantEffort: "high"},
		{name: "unsupported", harness: "agy", model: "gemini-pro-orchestrator", effort: "low", wantErr: true},
		{name: "unlisted bare family", harness: "agy", model: "gemini-4-neon", effort: "low", wantModel: "gemini-4-neon", wantEffort: "low"},
		{name: "no effort", harness: "agy", model: "gemini-4-neon-high", wantModel: "gemini-4-neon-high"},
		{name: "default keyword", harness: "agy", hc: config.HarnessConfig{DefaultModel: "default"}, model: "default", effort: " low ", wantEffort: "low"},
		{name: "other adapter", harness: "codex", model: "gpt-5-codex-high", effort: "low", wantModel: "gpt-5-codex-high", wantEffort: "low"},
	}
	reg := NewRegistry(config.DefaultConfig(t.TempDir()), &fakeRunner{})
	if err := reg.storeDiscoveredModels("agy", []string{"gemini-4-neon-high", "gemini-pro-orchestrator"}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotModel, gotEffort, err := reg.ResolveModelEffort(tt.harness, tt.hc, tt.model, tt.effort)
			if (err != nil) != tt.wantErr || gotModel != tt.wantModel || gotEffort != tt.wantEffort {
				t.Fatalf("got (%q, %q, %v), want (%q, %q, err=%v)", gotModel, gotEffort, err, tt.wantModel, tt.wantEffort, tt.wantErr)
			}
		})
	}
}

func TestLaunchDropsEffortTheAgyModelRejects(t *testing.T) {
	reg := NewRegistry(config.DefaultConfig(t.TempDir()), &fakeRunner{})
	if err := reg.storeDiscoveredModels("agy", []string{"gemini-4-neon-high", "gemini-pro-orchestrator"}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		harness, model string
		wantEffort     bool
	}{
		{"agy", "gemini-4-neon-high", false},
		{"agy", "gemini-pro-orchestrator", false},
		{"agy", "", true},
		{"agy", "gemini-4-neon", true},
		{"claude", "opus-high", true},
	}
	for _, tt := range tests {
		start, err := reg.BuildInteractiveCommand(tt.harness, tt.model, "low", "/tmp/prompt.md")
		if err != nil {
			t.Fatal(err)
		}
		resume, err := reg.BuildResumeCommand(tt.harness, tt.model, "low", nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, cmd := range [][]string{start, resume} {
			if got := strings.Contains(cmd[2], "--effort"); got != tt.wantEffort {
				t.Errorf("%s %q: effort flag present = %v, want %v in %q", tt.harness, tt.model, got, tt.wantEffort, cmd[2])
			}
		}
	}
}
