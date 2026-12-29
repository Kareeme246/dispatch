package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func withBlockedHosts(run model.Run, payload map[string]any) map[string]any {
	if blocked := ipc.BlockedHosts(run); len(blocked) > 0 {
		payload["sandbox_blocked"] = blocked
	}
	return payload
}

func sandboxFields(run model.Run) [][2]any {
	if !run.Sandboxed() {
		return nil
	}
	fields := [][2]any{{"sandbox", string(run.Sandbox.Provider)}}
	if run.Sandbox.Name == "" {
		return fields
	}
	state := "stopped"
	if run.Sandbox.Running {
		state = "running"
	}
	return append(fields, [2]any{"sandbox_name", run.Sandbox.Name}, [2]any{"sandbox_state", state})
}

func (a *app) localSandboxes(ctx context.Context) ([]model.SandboxStatus, []string) {
	settings, err := config.ReadSandbox(a.cfg.BaseDir)
	if err != nil {
		return nil, []string{err.Error() + "; new runs are refused until it is corrected"}
	}
	if settings.Provider == model.SandboxNone {
		return nil, nil
	}
	report, err := a.client.CheckSandbox(ctx, ipc.SandboxParams{Provider: settings.Provider})
	if err != nil {
		return nil, []string{"The sandbox could not be checked: " + err.Error()}
	}
	harnesses := []model.SandboxHarness{}
	hints := []string{}
	for _, check := range report.Checks {
		if n := len(harnesses); n == 0 || harnesses[n-1].Name != check.Harness {
			harnesses = append(harnesses, model.SandboxHarness{Name: check.Harness})
		}
		if last := &harnesses[len(harnesses)-1]; !check.OK && last.Problem == "" {
			last.Problem = check.Message
			hints = append(hints, strings.TrimSuffix(fmt.Sprintf("Sandbox for %s: %s; %s", check.Harness, check.Message, check.Fix), "; "))
		}
	}
	if report.Ready {
		hints = nil
	}
	return []model.SandboxStatus{model.NewSandboxStatus(settings.Provider, harnesses)}, hints
}

func addSandboxTable(doc *axi.Doc, sandboxes []model.SandboxStatus) {
	rows := [][]string{}
	for _, status := range sandboxes {
		for _, h := range status.Harnesses {
			state := "ready"
			if h.Problem != "" {
				state = "not ready"
			}
			rows = append(rows, []string{string(status.Provider), h.Name, state, h.Problem})
		}
		if len(status.Harnesses) == 0 {
			rows = append(rows, []string{string(status.Provider), "", "not ready", status.Problem})
		}
	}
	if len(rows) > 0 {
		doc.Table("sandboxes", []string{"provider", "harness", "status", "problem"}, rows)
	}
}
