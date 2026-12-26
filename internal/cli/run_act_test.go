package cli

import (
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func seedPermissionRun(t *testing.T) (string, string) {
	t.Helper()
	baseDir, runID := seedActionRun(t, model.RunBlocked)
	cfg := config.DefaultConfig(baseDir)
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	run, err := st.GetRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	run.BlockedOn = model.BlockedOnPermission
	run.Actions = []model.RunAction{
		{Kind: model.ActionApprove, Label: "approve", Pending: true, Prompt: "Bash command\n\ngo test ./...", PromptHash: "3f9c2a7d10b4e865"},
		{Kind: model.ActionDeny, Label: "deny", Pending: true, PromptHash: "3f9c2a7d10b4e865"},
		{Kind: model.ActionJump, Label: "jump", Pending: true},
	}
	if _, err := st.UpdateRun(run); err != nil {
		t.Fatal(err)
	}
	return baseDir, runID
}

func TestRunActionsShowsThePromptAndItsHash(t *testing.T) {
	baseDir, runID := seedPermissionRun(t)
	code, out, _ := runCLI(t, baseDir, newFakeRunner(), nil, "run", "actions")
	if code != 0 || !strings.Contains(out, runID) || !strings.Contains(out, "approve deny jump") {
		t.Fatalf("run actions (%d):\n%s", code, out)
	}
	code, out, _ = runCLI(t, baseDir, newFakeRunner(), nil, "run", "actions", runID)
	if code != 0 || !strings.Contains(out, "go test ./...") || !strings.Contains(out, "act "+runID+" approve --prompt 3f9c2a7d10b4e865") {
		t.Fatalf("run actions %s (%d):\n%s", runID, code, out)
	}
	code, out, _ = runCLI(t, baseDir, newFakeRunner(), nil, "run", "actions", runID, "--json")
	if code != 0 || !strings.Contains(out, "\"prompt_hash\"") {
		t.Fatalf("run actions --json (%d):\n%s", code, out)
	}
}

func TestRunActRefusesToAnswerAnUnreadPrompt(t *testing.T) {
	baseDir, runID := seedPermissionRun(t)
	runner := newFakeRunner()
	for _, kind := range []string{"approve", "deny"} {
		code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "act", runID, kind)
		if code == 0 || !strings.Contains(out+errOut, "needs --prompt") {
			t.Fatalf("run act %s without a hash (%d): %s%s", kind, code, out, errOut)
		}
	}
	code, out, errOut := runCLI(t, baseDir, runner, nil, "run", "act", runID, "launch-missiles")
	if code == 0 || !strings.Contains(out+errOut, "unknown action") {
		t.Fatalf("unknown action (%d): %s%s", code, out, errOut)
	}
}
