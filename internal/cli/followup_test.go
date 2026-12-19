package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestLinearIDsAreCanonicalizedForDuplicateRuns(t *testing.T) {
	baseDir, runner := setupSourcesProject(t, "")
	if code, out, _ := runCLI(t, baseDir, runner, nil, "project", "set", "demo-app", "--source", "linear=ENG"); code != 0 {
		t.Fatalf("project set failed (%d): %s", code, out)
	}
	start := func(id string) model.Run {
		t.Helper()
		code, out, _ := runCLI(t, baseDir, runner, nil, "run", "start", "--project", "demo-app", "--issue", id, "--harness", "claude", "--no-daemon", "--json")
		if code != 0 {
			t.Fatalf("run start %s failed (%d): %s", id, code, out)
		}
		var run model.Run
		if err := json.Unmarshal([]byte(out), &run); err != nil {
			t.Fatalf("invalid run json: %v\n%s", err, out)
		}
		return run
	}
	first := start("eng-12")
	second := start("ENG-12")
	if first.IssueID != "ENG-12" || second.ID != first.ID {
		t.Fatalf("expected eng-12 and ENG-12 to be one run with the canonical ID, got %+v and %+v", first, second)
	}
	hashed := start("#7")
	if hashed.Source != "github" || hashed.IssueID != "7" {
		t.Fatalf("expected a leading # to be dropped from GitHub IDs, got %+v", hashed)
	}
}

func TestUnreadySourcesAreReportedNotSkippedSilently(t *testing.T) {
	baseDir, runner := setupSourcesProject(t, "")
	if code, out, _ := runCLI(t, baseDir, runner, nil, "project", "set", "demo-app", "--source", "linear=ENG"); code != 0 {
		t.Fatalf("project set failed (%d): %s", code, out)
	}
	if err := os.WriteFile(filepath.Join(baseDir, "config.yaml"), []byte("onboarding_completed: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "ls", "--project", "demo-app")
	if !strings.Contains(out, "Linear skipped: set LINEAR_API_KEY") {
		t.Fatalf("expected a hint that Linear was skipped (%d):\n%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "ls", "--project", "demo-app", "--source", "github")
	if code != 0 || strings.Contains(out, "Linear skipped") {
		t.Fatalf("expected explicit --source github to omit skipped Linear hint (%d):\n%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "doctor", "--json")
	var report struct {
		Connectors []connectorStatus `json:"connectors"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("invalid doctor json (%d): %v\n%s", code, err, out)
	}
	var linear *connectorStatus
	for i := range report.Connectors {
		if report.Connectors[i].Name == "linear" {
			linear = &report.Connectors[i]
		}
	}
	if linear == nil || linear.Status != "unavailable" || !strings.Contains(linear.Note, "LINEAR_API_KEY") {
		t.Fatalf("expected doctor to report Linear as unavailable, got %+v", report.Connectors)
	}
}

func TestAmbiguousIDHintDoesNotSuggestGitHub(t *testing.T) {
	fixture, err := filepath.Abs(filepath.Join("..", "issues", "testdata", "connector.sh"))
	if err != nil {
		t.Fatal(err)
	}
	baseDir, runner := setupSourcesProject(t, "connectors:\n  tracker:\n    command: "+fixture+"\n")
	if code, out, _ := runCLI(t, baseDir, runner, nil, "project", "set", "demo-app", "--source", "linear=ENG", "--source", "tracker=PROJ"); code != 0 {
		t.Fatalf("project set failed (%d): %s", code, out)
	}
	code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "view", "T-12", "--project", "demo-app")
	if code == 0 || !strings.Contains(out, "more than one source") || !strings.Contains(out, "--source <source>") || strings.Contains(out, "--source github") {
		t.Fatalf("expected an ambiguity error with a generic --source hint (%d):\n%s", code, out)
	}
}
