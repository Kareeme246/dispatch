package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestRunKeepsItsRepoAndHooksWhenProjectAndConfigChange(t *testing.T) {
	world := &rexServer{}
	cfg, st, runner, d := setupTestEnv(t, func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "treehouse" && args[0] == "get" {
			return []byte(`{"path":"/tmp/wt-7","branch":"dispatch/7-abcd"}`), nil, nil
		}
		return world.run(dir, name, args)
	})
	cfg.Hooks.Design = []config.HookConfig{{Name: "sketch", Label: "Sketch", Prompt: "draw it as chosen"}}
	run, err := d.DispatchRun(context.Background(), model.DispatchRequest{
		Project: "dispatch", Source: "github", IssueID: "7", Harness: "claude", Task: model.TaskDesignImplement, DesignHook: "sketch",
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.MasterID == "" || run.Repo.Owner != "acme" || run.HookPrompts.Design == nil || run.HookPrompts.Review == nil {
		t.Fatalf("run does not carry what it needs: %+v", run)
	}
	cfg.Hooks.Design[0].Prompt = "something newer"
	if err := os.WriteFile(filepath.Join(run.RunDir, "system_prompt.md"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteProject("dispatch"); err != nil {
		t.Fatal(err)
	}

	if err := d.TickScheduler(context.Background()); err != nil {
		t.Fatal(err)
	}
	started, err := st.GetRun(run.ID)
	if err != nil || started.Status != model.RunWorking {
		t.Fatalf("expected the run to start without its project, got %s %q %v", started.Status, started.ErrorMsg, err)
	}
	prompt, err := os.ReadFile(filepath.Join(run.RunDir, "system_prompt.md"))
	if err != nil || !strings.Contains(string(prompt), "draw it as chosen") || !strings.Contains(string(prompt), started.WorktreePath) {
		t.Fatalf("system prompt was not rendered for this start: %s %v", prompt, err)
	}
	if !runner.hasCall(func(c runnerCall) bool {
		return c.Name == "treehouse" && c.Dir == run.Repo.Path
	}) {
		t.Fatal("treehouse did not run in the repo stored on the run")
	}
}

func TestPromptsExistBeforeARunIsVisible(t *testing.T) {
	_, st, _, d := setupTestEnv(t, nil)
	run, err := d.createQueuedRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "run-1", Project: "dispatch", Task: model.TaskImplement, Status: model.RunQueued}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(st.RunsDir(), "dispatch", "bad", "task_prompt.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := d.createQueuedRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "bad", Project: "dispatch"}, nil); err == nil {
		t.Fatal("expected the prompt write to fail")
	}
	if _, err := st.GetRun("bad"); err == nil {
		t.Fatal("a run without prompts became visible")
	}
	if _, err := os.Stat(filepath.Join(run.RunDir, "task_prompt.md")); err != nil {
		t.Fatal(err)
	}
}

func TestSaveIfStatusFailsWhenTheRunCannotBeRead(t *testing.T) {
	cfg, st, _, d := setupTestEnv(t, nil)
	missing := model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "never-saved", Status: model.RunProvisioning}
	if d.saveIfStatus(&missing, model.RunProvisioning) {
		t.Fatal("a run that is not in the store was treated as saved")
	}
	run, err := st.CreateRun(model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: "run-1", Project: "dispatch", Status: model.RunProvisioning})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.StatePath(), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if d.saveIfStatus(&run, model.RunProvisioning) {
		t.Fatal("an unreadable state was treated as saved")
	}
}
