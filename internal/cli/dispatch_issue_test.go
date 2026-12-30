package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestRunStartWithTitleCreatesADispatchIssue(t *testing.T) {
	baseDir, runner := setupSourcesProject(t, "")
	bodyFile := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(bodyFile, []byte("Fix the sidebar widths.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, _ := runCLI(t, baseDir, runner, nil, "run", "start", "--project", "demo-app", "--title", "Bump lipgloss", "--body-file", bodyFile, "--harness", "claude", "--no-daemon", "--json")
	if code != 0 {
		t.Fatalf("run start --title failed (%d): %s", code, out)
	}
	var run model.Run
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid run json: %v\n%s", err, out)
	}
	if run.Source != model.SourceDispatch || run.IssueID != "D-1" || run.IssueTitle != "Bump lipgloss" {
		t.Fatalf("expected a run on dispatch issue D-1, got %+v", run)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "ls", "--project", "demo-app", "--source", "dispatch")
	if code != 0 || !strings.Contains(out, "D-1") || !strings.Contains(out, "Bump lipgloss") {
		t.Fatalf("expected issue ls to show D-1 (%d): %s", code, out)
	}
	code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "view", "dispatch:D-1", "--project", "demo-app")
	if code != 0 || !strings.Contains(out, "Fix the sidebar widths.") {
		t.Fatalf("expected issue view to show the body (%d): %s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "close", "dispatch:d-1", "--project", "demo-app")
	if code != 0 || !strings.Contains(out, "closed") {
		t.Fatalf("issue close failed (%d): %s", code, out)
	}
	code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "ls", "--project", "demo-app", "--source", "dispatch")
	if code != 0 || strings.Contains(out, "D-1") {
		t.Fatalf("expected the closed issue out of the open list (%d): %s", code, out)
	}
	code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "reopen", "dispatch:D-1", "--project", "demo-app", "--json")
	if code != 0 || !strings.Contains(out, `"state": "open"`) {
		t.Fatalf("issue reopen failed (%d): %s", code, out)
	}
}

func TestRunStartNewIssueValidation(t *testing.T) {
	baseDir, runner := setupSourcesProject(t, "")
	cases := map[string][]string{
		"body without title":   {"--body", "only a body"},
		"body with issue":      {"--issue", "github:42", "--body", "x"},
		"issue without source": {"--issue", "42"},
		"list without source":  {"--issue", "github:42,ENG-7"},
		"body and body file":   {"--title", "x", "--body", "a", "--body-file", "b"},
		"no issue nor title":   {},
		"missing body file":    {"--title", "x", "--body-file", filepath.Join(t.TempDir(), "missing")},
	}
	for name, extra := range cases {
		args := append([]string{"run", "start", "--project", "demo-app", "--harness", "claude", "--no-daemon"}, extra...)
		if code, out, errOut := runCLI(t, baseDir, runner, nil, args...); code == 0 {
			t.Fatalf("%s: expected failure, got: %s %s", name, out, errOut)
		}
	}
	if code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "close", "github:42", "--project", "demo-app"); code == 0 || !strings.Contains(out, "not a dispatch issue") {
		t.Fatalf("expected closing a GitHub issue to be refused (%d): %s", code, out)
	}
	if code, out, _ := runCLI(t, baseDir, runner, nil, "project", "set", "demo-app", "--source", "dispatch=x"); code == 0 {
		t.Fatalf("expected dispatch to refuse a source setting: %s", out)
	}
}

func TestDispatchIssuesJoinCreateAndMultiIssueDispatch(t *testing.T) {
	baseDir, runner := setupSourcesProject(t, "")
	start := []string{"run", "start", "--project", "demo-app", "--harness", "claude", "--no-daemon", "--json"}

	for _, title := range []string{"First", "Second"} {
		code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "create", "--project", "demo-app", "--source", "dispatch", "--title", title)
		if code != 0 || !strings.Contains(out, "source: dispatch") {
			t.Fatalf("issue create --source dispatch failed (%d): %s", code, out)
		}
	}
	if code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "create", "--project", "demo-app", "--source", "dispatch", "--title", "x", "--label", "bug"); code == 0 || !strings.Contains(out, "only a title and a description") {
		t.Fatalf("expected unsupported fields refused (%d): %s", code, out)
	}
	if code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "create", "--project", "demo-app", "--schema", "--json"); code != 0 || !strings.Contains(out, `"source": "github"`) {
		t.Fatalf("expected the tracker to stay the default create source (%d): %s", code, out)
	}

	cases := map[string][]model.RunIssue{
		"dispatch:D-1,dispatch:d-2": {{Source: "dispatch", ID: "D-1"}, {Source: "dispatch", ID: "D-2"}},
		"dispatch:D-2,github:7":     {{Source: "dispatch", ID: "D-2"}, {Source: "github", ID: "7"}},
	}
	for list, want := range cases {
		code, out, _ := runCLI(t, baseDir, runner, nil, append(start, "--issue", list)...)
		if code != 0 {
			t.Fatalf("%s: run start failed (%d): %s", list, code, out)
		}
		var run model.Run
		if err := json.Unmarshal([]byte(out), &run); err != nil {
			t.Fatalf("%s: invalid run json: %v\n%s", list, err, out)
		}
		if len(run.Issues) != len(want) {
			t.Fatalf("%s: unexpected issues %+v", list, run.Issues)
		}
		for i := range want {
			if run.Issues[i].Source != want[i].Source || run.Issues[i].ID != want[i].ID {
				t.Fatalf("%s: unexpected issues %+v", list, run.Issues)
			}
		}
	}
}

func TestIssueLsStillFailsWhenTheTrackerFails(t *testing.T) {
	baseDir, runner := setupSourcesProject(t, "")
	runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "gh-axi" {
			return nil, []byte("gh-axi: not logged in"), errors.New("exit 1")
		}
		return runner.defaultHandle(dir, name, args)
	}
	if code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "ls", "--project", "demo-app"); code == 0 || !strings.Contains(out, "GitHub failed") {
		t.Fatalf("expected a tracker failure not to look like an empty list (%d): %s", code, out)
	}
	if code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "create", "--project", "demo-app", "--source", "dispatch", "--title", "Local"); code != 0 {
		t.Fatalf("issue create failed (%d): %s", code, out)
	}
	if code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "ls", "--project", "demo-app"); code != 0 || !strings.Contains(out, "Local") || !strings.Contains(out, "GitHub failed") {
		t.Fatalf("expected dispatch issues listed next to the tracker failure (%d): %s", code, out)
	}
}
