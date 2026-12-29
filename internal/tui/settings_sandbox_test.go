package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (d *fakeDaemon) CheckSandbox(_ context.Context, params ipc.SandboxParams) (ipc.SandboxReport, error) {
	report := ipc.SandboxReport{Provider: params.Provider, Ready: params.Provider == model.SandboxOpenShell}
	if !report.Ready {
		report.Checks = []ipc.SandboxCheck{{Host: "local", Harness: "claude", ID: "tool", Message: "sbx is not installed", Fix: "install Docker Sandboxes"}}
	}
	return report, nil
}

func TestSettingsChangeTheSandboxOnlyWhenItIsReady(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width, m.height = 100, 40
	m.hosts = []model.HostMetrics{{Alias: "local", IsLocal: true, Sandboxes: []model.SandboxStatus{
		model.NewSandboxStatus(model.SandboxOpenShell, []model.SandboxHarness{{Name: "claude"}, {Name: "codex", Problem: "there is no codex credential"}}),
	}}}
	sendKey(m, ",")
	m.settingsModal.tab = settingsTabWorkflow
	m.settingsModal.workflow.cursor = workflowRowSandbox
	if view := viewText(m); !strings.Contains(view, "openshell ready for claude") || !strings.Contains(view, "none, agents run on the machine itself") {
		t.Fatalf("view:\n%s", view)
	}

	press := func() {
		if cmd := sendKey(m, "enter"); cmd != nil {
			m.Update(cmd())
		}
	}
	press()
	if m.cfg.Sandbox.Provider != model.SandboxNone {
		t.Fatalf("docker was saved although it is not ready")
	}
	if view := viewText(m); !strings.Contains(view, "sbx is not installed; install Docker Sandboxes") {
		t.Fatalf("view:\n%s", view)
	}

	press()
	saved, err := config.ReadSandbox(m.cfg.BaseDir)
	if err != nil || saved.Provider != model.SandboxOpenShell {
		t.Fatalf("saved %+v, %v", saved, err)
	}
	press()
	if saved, err = config.ReadSandbox(m.cfg.BaseDir); err != nil || saved.Provider != model.SandboxOpenShell {
		t.Fatalf("tart was saved although it is not ready: %+v, %v", saved, err)
	}
	press()
	if saved, err = config.ReadSandbox(m.cfg.BaseDir); err != nil || saved.Provider != model.SandboxNone {
		t.Fatalf("saved %+v, %v", saved, err)
	}
}

func TestTheCloseDialogDoesNotOfferToSaveASandbox(t *testing.T) {
	run := model.Run{ID: "run-1", Status: model.RunParked, Sandbox: model.RunSandbox{Provider: model.SandboxOpenShell, Name: "dsp-aaaaaa-bbbbbbbb", Launched: true}}
	confirm := newCloseConfirmModal(run, "uncommitted changes")
	if confirm.canSave || confirm.canSuspend {
		t.Fatalf("offers save=%v suspend=%v", confirm.canSave, confirm.canSuspend)
	}
}
