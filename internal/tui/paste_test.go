package tui

import (
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestPasteWorksAcrossAllModalInputs(t *testing.T) {
	t.Run("settings add harness profile", func(t *testing.T) {
		m, _, _, _ := newTestHarnessModel(t)
		sendKey(m, ",")
		sendKey(m, "e")
		sendKey(m, "n")
		m.Update(tea.PasteMsg{Content: "claude-work"})
		if got := m.settingsModal.nameInput.Value(); got != "claude-work" {
			t.Fatalf("expected pasted profile name, got %q", got)
		}
		sendKey(m, "enter")
		sendKey(m, "enter")
		m.Update(tea.PasteMsg{Content: "CLAUDE_CONFIG_DIR=~/.claude-work"})
		if got := m.settingsModal.envInput.Value(); got != "CLAUDE_CONFIG_DIR=~/.claude-work" {
			t.Fatalf("expected pasted env override, got %q", got)
		}
	})

	t.Run("add project manual path", func(t *testing.T) {
		m, _, _, _ := newTestHarnessModel(t)
		m.addProjModal = newAddProjectModal(m.runner, m.store)
		sendKey(m, "t")
		m.Update(tea.PasteMsg{Content: "/tmp/my-repo"})
		if got := m.addProjModal.input.Value(); got != "/tmp/my-repo" {
			t.Fatalf("expected pasted repo path, got %q", got)
		}
	})

	t.Run("add host alias endpoint and root", func(t *testing.T) {
		m, _, _, _ := newTestHarnessModel(t)
		m.addHostModal = newRegisterHostModal(m.hostsMgr)
		m.addHostModal.step = hostStepAlias
		m.addHostModal.focusCurrentInput()
		m.Update(tea.PasteMsg{Content: "pro16"})
		if got := m.addHostModal.aliasInput.Value(); got != "pro16" {
			t.Fatalf("expected pasted host alias, got %q", got)
		}

		sendKey(m, "enter")
		m.Update(tea.PasteMsg{Content: "pro16.local:7777"})
		if got := m.addHostModal.endpointInput.Value(); got != "pro16.local:7777" {
			t.Fatalf("expected pasted host endpoint, got %q", got)
		}

		sendKey(m, "enter")
		m.Update(tea.PasteMsg{Content: "~/Code/Projects"})
		if got := m.addHostModal.rootInput.Value(); got != "~/Code/Projects" {
			t.Fatalf("expected pasted projects root, got %q", got)
		}
	})

	t.Run("dispatch wizard custom model and context", func(t *testing.T) {
		m, _, _, _ := newTestHarnessModel(t)
		proj, _ := m.selectedProject()
		m.wizard = newDispatchWizard(m.cfg, proj, model.Issue{Source: model.SourceGitHub, ID: "42", Title: "Fix paste"}, m.harnesses, m.hosts, m.harnessReg)
		m.wizard.editingCustomModel = true
		m.wizard.customModelInput.Focus()
		m.Update(tea.PasteMsg{Content: "claude-opus-4-6"})
		if got := m.wizard.customModelInput.Value(); got != "claude-opus-4-6" {
			t.Fatalf("expected pasted custom model, got %q", got)
		}

		m.wizard.editingCustomModel = false
		m.wizard.stepIdx = slices.Index(m.wizard.steps, stepContext)
		m.wizard.syncCursorForCurrentStep()
		m.Update(tea.PasteMsg{Content: "Keep changes minimal\nand tested"})
		if got := m.wizard.contextInput.Value(); got != "Keep changes minimal\nand tested" {
			t.Fatalf("expected pasted multi-line context, got %q", got)
		}
	})
}
