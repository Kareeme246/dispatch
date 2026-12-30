package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestRunStartContextReachesRunAndPrompt(t *testing.T) {
	for _, flag := range []string{"--context", "--subagents-note"} {
		t.Run(flag, func(t *testing.T) {
			baseDir := t.TempDir()
			repoDir := filepath.Join(t.TempDir(), "demo-app")
			if err := os.MkdirAll(repoDir, 0o755); err != nil {
				t.Fatal(err)
			}
			runner := newFakeRunner()
			if code, out, _ := runCLI(t, baseDir, runner, nil, "project", "add", repoDir); code != 0 {
				t.Fatalf("project add failed (%d): %s", code, out)
			}
			code, out, _ := runCLI(t, baseDir, runner, nil, "run", "start", "--project", "demo-app", "--issue", "github:42",
				"--harness", "claude", "--no-daemon", "--json", flag, " Use the new API.\nKeep it small. ")
			if code != 0 {
				t.Fatalf("run start failed (%d): %s", code, out)
			}
			var run model.Run
			if err := json.Unmarshal([]byte(out), &run); err != nil {
				t.Fatalf("unmarshal run json: %v\nout=%s", err, out)
			}
			const want = "Use the new API.\nKeep it small."
			if run.Context != want || run.SubagentsNote != "" {
				t.Fatalf("context = %q, note = %q", run.Context, run.SubagentsNote)
			}
			for _, name := range []string{"system_prompt.md", "prompt.md"} {
				prompt, err := os.ReadFile(filepath.Join(run.RunDir, name))
				if err != nil || strings.Count(string(prompt), want) != 1 {
					t.Fatalf("%s should contain the context once (err %v):\n%s", name, err, prompt)
				}
			}
			code, out, _ = runCLI(t, baseDir, runner, nil, "run", "inspect", run.ID)
			if code != 0 || !strings.Contains(out, "context: ") {
				t.Fatalf("inspect (%d) misses context:\n%s", code, out)
			}
		})
	}
}

func TestRunStartRejectsConflictingAgyEffort(t *testing.T) {
	baseDir := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "demo-app")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner()
	if code, out, _ := runCLI(t, baseDir, runner, nil, "project", "add", repoDir); code != 0 {
		t.Fatalf("project add failed (%d): %s", code, out)
	}
	code, out, _ := runCLI(t, baseDir, runner, nil, "run", "start", "--project", "demo-app", "--issue", "github:42",
		"--harness", "agy", "--model", "gemini-4-neon-high", "--effort", "low", "--no-daemon")
	if code != 2 || !strings.Contains(out, "conflicts with effort") {
		t.Fatalf("expected a usage error, got %d: %s", code, out)
	}
}
