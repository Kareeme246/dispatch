package harness

import (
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
		{name: "no effort", harness: "agy", model: "gemini-4-neon-high", wantModel: "gemini-4-neon-high"},
		{name: "default keyword", harness: "agy", hc: config.HarnessConfig{DefaultModel: "default"}, model: "default", effort: " low ", wantEffort: "low"},
		{name: "other adapter", harness: "codex", model: "gpt-5-codex-high", effort: "low", wantModel: "gpt-5-codex-high", wantEffort: "low"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotModel, gotEffort, err := ResolveModelEffort(tt.harness, tt.hc, tt.model, tt.effort)
			if (err != nil) != tt.wantErr || gotModel != tt.wantModel || gotEffort != tt.wantEffort {
				t.Fatalf("got (%q, %q, %v), want (%q, %q, err=%v)", gotModel, gotEffort, err, tt.wantModel, tt.wantEffort, tt.wantErr)
			}
		})
	}
}
