package daemon

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func launches(runner *fakeRunner) bool {
	return runner.hasCall(func(c runnerCall) bool {
		return c.Name == "treehouse" && c.Args[0] == "get" || c.Name == "rex" && len(c.Args) > 1 && c.Args[0] == "window" && c.Args[1] == "new"
	})
}

func TestUnknownSandboxSettingRefusesTheRun(t *testing.T) {
	for name, content := range map[string]string{
		"unknown value":   "sandbox:\n  provider: podman\n",
		"unreadable file": "sandbox: [\n",
		"missing file":    "",
	} {
		t.Run(name, func(t *testing.T) {
			cfg, st, runner, d := setupTestEnv(t, nil)
			d.sandboxSettings = func() (config.SandboxConfig, error) { return config.ReadSandbox(cfg.BaseDir) }
			if content != "" {
				if err := os.WriteFile(cfg.ConfigPath(), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := d.DispatchRun(context.Background(), model.DispatchRequest{Project: "dispatch", Source: "github", IssueID: "1", Harness: "claude"})
			if err == nil || !strings.Contains(err.Error(), "needs a sandbox") {
				t.Fatalf("expected a refusal, got %v", err)
			}
			if runs, _ := st.ListRuns(store.RunFilter{}); len(runs) != 0 || launches(runner) {
				t.Fatalf("nothing may be created or started, got %+v", runs)
			}
		})
	}
}

func TestEveryNewRunReadsTheSettingFromDisk(t *testing.T) {
	cfg, st, _, d := setupTestEnv(t, nil)
	d.sandboxSettings = func() (config.SandboxConfig, error) { return config.ReadSandbox(cfg.BaseDir) }
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	start := func(issue string) model.Run {
		run, err := d.DispatchRun(context.Background(), model.DispatchRequest{Project: "dispatch", Source: "github", IssueID: issue, Harness: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	before := start("1")
	other, err := config.Load(cfg.BaseDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Update(func(c *config.Config) { c.Sandbox.Provider = model.SandboxOpenShell }); err != nil {
		t.Fatal(err)
	}
	after := start("2")
	if after.Sandbox.Provider != model.SandboxOpenShell {
		t.Fatalf("the running daemon used an old setting: %+v", after.Sandbox)
	}
	if kept, _ := st.GetRun(before.ID); kept.Sandbox.Provider != model.SandboxNone {
		t.Fatalf("an existing run changed its provider: %+v", kept.Sandbox)
	}
}

func TestRunsThatCannotBeSandboxedAreRefusedWhenCreated(t *testing.T) {
	cfg, st, _, d := setupTestEnv(t, nil)
	d.sandboxSettings = func() (config.SandboxConfig, error) {
		return config.SandboxConfig{Provider: model.SandboxOpenShell}, nil
	}
	cfg.Harnesses["claude-work"] = config.HarnessConfig{Adapter: "claude", Env: map[string]string{"CLAUDE_CONFIG_DIR": "/x"}}
	for _, p := range []model.Project{
		{Name: "gitlab", Owner: "acme", Repo: "app", GitHost: "gitlab.com"},
		{Name: "odd", Owner: "acme", Repo: "app;rm -rf ~", GitHost: "github.com"},
		{Name: "dots", Owner: "..", Repo: "app", GitHost: "github.com"},
	} {
		if _, err := st.UpsertProject(p); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		req  model.DispatchRequest
		want string
	}{
		"pi":              {model.DispatchRequest{Project: "dispatch", Harness: "pi"}, "cannot run in a sandbox"},
		"opencode":        {model.DispatchRequest{Project: "dispatch", Harness: "opencode"}, "cannot run in a sandbox"},
		"account profile": {model.DispatchRequest{Project: "dispatch", Harness: "claude-work"}, "CLAUDE_CONFIG_DIR"},
		"other git host":  {model.DispatchRequest{Project: "gitlab", Harness: "claude"}, "github.com"},
		"shell in name":   {model.DispatchRequest{Project: "odd", Harness: "claude"}, "not a GitHub repository name"},
		"dots":            {model.DispatchRequest{Project: "dots", Harness: "claude"}, "not a GitHub repository name"},
		"lavish":          {model.DispatchRequest{Project: "dispatch", Harness: "claude", Task: model.TaskDesign, DesignHook: "lavish-axi"}, "Lavish"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.req.Source, tc.req.IssueID = "github", "1"
			if _, err := d.DispatchRun(context.Background(), tc.req); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
	run, err := d.DispatchRun(context.Background(), model.DispatchRequest{Project: "dispatch", Source: "github", IssueID: "1", Harness: "codex", Task: model.TaskDesign})
	if err != nil || run.DesignHook != "native-plan" {
		t.Fatalf("a sandboxed design run must use the written plan, got %q, %v", run.DesignHook, err)
	}
}

func TestARunWithoutAKnownProviderNeverStartsOnTheHost(t *testing.T) {
	for _, provider := range []model.SandboxProvider{"", "podman"} {
		_, st, runner, d := setupTestEnv(t, nil)
		run := newLifecycleRun(t, st, "run-odd", model.RunProvisioning)
		run.Sandbox.Provider, run.RexBlockID = provider, ""
		if _, err := st.UpdateRun(run); !errors.Is(err, store.ErrSandboxChanged) {
			t.Fatalf("the provider of a run must not change, got %v", err)
		}
		if d.provisionAndStart(context.Background(), run) || launches(runner) {
			t.Fatalf("provider %q started an agent on the host", provider)
		}
		if _, err := st.CreateRun(model.Run{ID: "new", Project: "dispatch", Sandbox: model.RunSandbox{Provider: provider}}); err == nil {
			t.Fatalf("a run with provider %q was created", provider)
		}
	}
}
