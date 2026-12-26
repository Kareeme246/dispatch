package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func loadV040(t *testing.T, edit func(string) string) *Config {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "v0.4.0-config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return loadRaw(t, edit(string(raw)))
}

func loadRaw(t *testing.T, raw string) *Config {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return cfg
}

func reviewNames(cfg *Config) string {
	names := make([]string, 0, len(cfg.Hooks.Review))
	for _, h := range cfg.Hooks.Review {
		names = append(names, h.Name)
	}
	return strings.Join(names, ",")
}

func TestStockV040ConfigKeepsItsDefaultDelivery(t *testing.T) {
	cases := map[string]model.Delivery{
		"adversarial":  {Review: "adversarial", Merge: model.MergeYolo},
		"human-review": {Review: "self", Merge: model.MergeHuman},
		"direct-pr":    {Review: "self", Merge: model.MergeYolo},
	}
	for method, want := range cases {
		cfg := loadV040(t, func(raw string) string {
			return strings.Replace(raw, "default_delivery: adversarial", "default_delivery: "+method, 1)
		})
		if got := cfg.DefaultDelivery(); got != want {
			t.Errorf("default_delivery %s loads as %+v, want %+v", method, got, want)
		}
		if got := reviewNames(cfg); got != "adversarial,self" {
			t.Errorf("%s: stock delivery hooks became extra review hooks: %s", method, got)
		}
	}
}

func TestV040CustomDeliveryHooksKeepWorking(t *testing.T) {
	cfg := loadV040(t, func(raw string) string {
		raw = strings.Replace(raw, "default_delivery: adversarial", "default_delivery: ship-it", 1)
		raw = strings.Replace(raw, "to open a pull request for human review without merging.", "to open a DRAFT pull request.", 1)
		raw = strings.Replace(raw, "validate and deliver the branch through all required gates.", "validate it with --strict.", 1)
		return strings.TrimRight(raw, "\n") + "\n        - name: ship-it\n          label: Ship It\n          prompt: Run ./ship.sh\n"
	})
	if got := reviewNames(cfg); got != "adversarial,self,human-review,ship-it" {
		t.Fatalf("review hooks = %s", got)
	}
	if got := cfg.DefaultDelivery(); got != (model.Delivery{Review: "ship-it", Merge: model.MergeHuman}) {
		t.Fatalf("a custom delivery left the PR open before, got %+v", got)
	}
	if got := cfg.ResolveDelivery("human-review"); got != (model.Delivery{Review: "human-review", Merge: model.MergeHuman}) {
		t.Fatalf("an edited human-review prompt must stay in use, got %+v", got)
	}
	for name, want := range map[string]string{"adversarial": "--strict", "human-review": "DRAFT", "ship-it": "./ship.sh"} {
		if hook, _ := cfg.FindReviewHook(name); !strings.Contains(hook.Prompt, want) {
			t.Errorf("%s lost its custom prompt: %q", name, hook.Prompt)
		}
	}

	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(cfg.ConfigPath())
	if err != nil || strings.Contains(string(saved), "delivery:") {
		t.Fatalf("a saved config must use the new keys only (err=%v)", err)
	}
	again, err := Load(cfg.BaseDir)
	if err != nil || again.DefaultDelivery() != cfg.DefaultDelivery() || reviewNames(again) != reviewNames(cfg) {
		t.Fatalf("round trip changed the config: %v %+v", err, again.Hooks)
	}
}

func TestNewReviewKeysWinOverOldOnes(t *testing.T) {
	cfg := loadRaw(t, "hooks:\n  default_delivery: direct-pr\n  default_merge: Human\n  delivery:\n    - name: lint\n      prompt: old\n  review:\n    - name: lint\n      prompt: new\n")
	if got := cfg.DefaultDelivery(); got != (model.Delivery{Review: "self", Merge: model.MergeHuman}) {
		t.Fatalf("got %+v", got)
	}
	if hook, _ := cfg.FindReviewHook("lint"); hook.Prompt != "new" {
		t.Fatalf("expected hooks.review to win, got %q", hook.Prompt)
	}
}

func TestUnknownDefaultMergeIsRejected(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("hooks:\n  default_merge: auto\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "hooks.default_merge") {
		t.Fatalf("expected a clear error instead of a guess about merging, got %v", err)
	}
}

func TestDefaultsMatchThePreviousDelivery(t *testing.T) {
	if got := DefaultConfig(t.TempDir()).DefaultDelivery(); got != (model.Delivery{Review: "adversarial", Merge: model.MergeYolo}) {
		t.Fatalf("got %+v", got)
	}
}
