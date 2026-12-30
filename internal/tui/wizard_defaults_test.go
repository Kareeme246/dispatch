package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestWizardSetDefaultAndFinishWithDefaults(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.mainTab = tabIssues
	m.openDispatchWizardForIssue(m.issues[0])
	w := m.wizard
	if w == nil {
		t.Fatal("expected wizard open")
	}

	// Move to "Implement" (index 1 on stepTask) and save as default with s.
	sendKey(m, "j")
	sendKey(m, "s")
	if m.cfg.Defaults.Task != model.TaskImplement {
		t.Fatalf("expected saved task default implement, got %q", m.cfg.Defaults.Task)
	}
	reloaded, err := config.Load(m.cfg.BaseDir)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if reloaded.Defaults.Task != model.TaskImplement {
		t.Fatalf("expected persisted task default implement on disk, got %q", reloaded.Defaults.Task)
	}

	hint := w.stepHint(120)
	if !strings.Contains(hint, "set default s") || !strings.Contains(hint, "finish w/ defaults f") {
		t.Fatalf("expected default hints in wizard hint bar, got %q", hint)
	}
	view := viewText(m)
	if !strings.Contains(view, "Implement (default)") {
		t.Fatalf("expected (default) marker on saved default option:\n%s", view)
	}

	// Save additional defaults directly on config and verify finish w/ defaults uses all of them.
	if err := m.cfg.Update(func(c *config.Config) {
		c.Defaults.TargetHost = "mac-studio"
		c.Defaults.Priority = model.PriorityHigh
		c.Defaults.Subagents = model.SubagentsSmall
		c.Hooks.DefaultReview = model.ReviewSelf
		c.Hooks.DefaultMerge = model.MergeHuman
	}); err != nil {
		t.Fatalf("update config defaults: %v", err)
	}

	sendKey(m, "f")
	if w.currentStep() != stepConfirm {
		t.Fatalf("expected f to jump to confirm step, got %v", w.currentStep())
	}
	if w.req.Task != model.TaskImplement {
		t.Fatalf("expected Task=implement, got %q", w.req.Task)
	}
	if w.req.TargetHost != "mac-studio" {
		t.Fatalf("expected TargetHost=mac-studio, got %q", w.req.TargetHost)
	}
	if w.req.Priority != model.PriorityHigh {
		t.Fatalf("expected Priority=high, got %q", w.req.Priority)
	}
	if w.req.Subagents != model.SubagentsSmall {
		t.Fatalf("expected Subagents=small, got %q", w.req.Subagents)
	}
	if w.req.ReviewMethod != model.ReviewSelf || w.req.MergePolicy != model.MergeHuman {
		t.Fatalf("expected review=self merge=human, got review=%q merge=%q", w.req.ReviewMethod, w.req.MergePolicy)
	}
}

func TestWizardDefaultKeysFollowKeysToml(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	keysPath := filepath.Join(t.TempDir(), "keys.toml")
	content := "[keys.wizard]\ns = \"no_op\"\nf = \"no_op\"\nD = \"wizard_set_default\"\nF = \"wizard_finish_defaults\"\n"
	if err := os.WriteFile(keysPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	km, warnings := loadKeyMap(keysPath)
	if len(warnings) != 0 {
		t.Fatalf("unexpected keys.toml warnings: %v", warnings)
	}
	m.keys = km
	m.openDispatchWizardForIssue(m.issues[0])

	hint := m.wizard.stepHint(120)
	if !strings.Contains(hint, "set default ⇧D") || !strings.Contains(hint, "finish w/ defaults ⇧F") {
		t.Fatalf("expected rebound hints in wizard hint bar, got %q", hint)
	}
	if strings.Contains(hint, "set default s") || strings.Contains(hint, "finish w/ defaults f") {
		t.Fatalf("expected unbound defaults hidden from hint bar, got %q", hint)
	}

	sendKey(m, "f")
	if m.wizard.currentStep() == stepConfirm {
		t.Fatal("unbound f must not trigger finish w/ defaults")
	}
	sendKey(m, "D")
	if m.cfg.Defaults.Task != model.TaskDesign {
		t.Fatalf("expected rebound D to save task default, got %q", m.cfg.Defaults.Task)
	}
	sendKey(m, "F")
	if m.wizard.currentStep() != stepConfirm {
		t.Fatalf("expected rebound F to jump to confirm, got %v", m.wizard.currentStep())
	}
}
