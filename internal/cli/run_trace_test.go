package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/usage"
)

func seedTracedRuns(t *testing.T) string {
	t.Helper()
	baseDir := t.TempDir()
	cfg := config.DefaultConfig(baseDir)
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	begin := time.Now().Add(-5 * time.Hour).UTC().Truncate(time.Second)
	add := func(id, host string, start time.Time) model.Run {
		started, finished := start.Add(10*time.Minute), start.Add(3*time.Hour)
		run := model.Run{
			ID: id, Project: "app", Source: "github", IssueID: "7", Harness: "claude", AssignedHost: host, Status: model.RunFinished,
			CreatedAt: start, StartedAt: &started, FinishedAt: &finished, RunDir: filepath.Join(cfg.RunsDir(), id),
			Sandbox: model.RunSandbox{Provider: model.SandboxNone},
		}
		if _, err := st.CreateRun(run); err != nil {
			t.Fatal(err)
		}
		return run
	}
	run := add("run-studio", "studio", begin)
	for _, e := range []model.RunEvent{
		{Timestamp: begin.Add(10 * time.Minute), Status: model.RunWorking},
		{Timestamp: begin.Add(40 * time.Minute), Status: model.RunBlocked},
		{Timestamp: begin.Add(100 * time.Minute), Status: model.RunWorking},
		{Timestamp: begin.Add(180 * time.Minute), Status: model.RunFinished},
	} {
		if err := st.AppendEvent(run.RunDir, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(run.RunDir, usage.FileName), []byte(`{"input_tokens":1000,"output_tokens":200,"cache_read_tokens":9000,"cost_usd":1.5}`), 0o600); err != nil {
		t.Fatal(err)
	}
	add("run-old", "studio", begin.AddDate(0, 0, -20))
	return baseDir
}

func TestRunTraceShowsTimeMachineAndRecordedUsage(t *testing.T) {
	baseDir := seedTracedRuns(t)
	code, out, _ := runCLI(t, baseDir, newFakeRunner(), nil, "run", "trace", "--fields", "id,host,worked,waited,tokens,cached,cost")
	if code != 0 {
		t.Fatalf("run trace failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "run-studio,studio,1h 50m,1h 00m,1200,9000,$1.50") || strings.Contains(out, "run-old") {
		t.Fatalf("unexpected trace of the last week:\n%s", out)
	}
	code, out, _ = runCLI(t, baseDir, newFakeRunner(), nil, "run", "trace", "--days", "0", "--fields", "id,worked,tokens,cost")
	if code != 0 || !strings.Contains(out, "run-old,≤2h 50m,,\n") {
		t.Fatalf("a run without a log or usage should say so (%d):\n%s", code, out)
	}
}

func TestRunTraceJSON(t *testing.T) {
	code, out, _ := runCLI(t, seedTracedRuns(t), newFakeRunner(), nil, "run", "trace", "--days", "0", "--json")
	if code != 0 {
		t.Fatalf("run trace --json failed (%d): %s", code, out)
	}
	var got []struct {
		ID     string
		Host   string
		Issues []model.RunIssue
		Spans  []struct{ Phase string }
		Usage  *struct {
			Cost float64 `json:"cost_usd"`
		}
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	if len(got) != 2 || got[0].ID != "run-old" || got[0].Usage != nil || got[0].Spans[1].Phase != "unlogged" {
		t.Fatalf("unexpected oldest run: %+v", got)
	}
	if got[1].Usage == nil || got[1].Usage.Cost != 1.5 || len(got[1].Spans) != 4 || got[1].Spans[2].Phase != "waiting" {
		t.Fatalf("unexpected newest run: %+v", got[1])
	}
	if issues := got[1].Issues; len(issues) != 1 || issues[0].Source != "github" || issues[0].ID != "7" || got[1].Host != "studio" {
		t.Fatalf("the issue should name its source: %+v", got[1])
	}
}

func TestRunTraceRefusesNegativeDays(t *testing.T) {
	if code, out, _ := runCLI(t, t.TempDir(), newFakeRunner(), nil, "run", "trace", "--days", "-1"); code != 2 || !strings.Contains(out, "invalid --days -1") {
		t.Fatalf("exit %d: %s", code, out)
	}
}
