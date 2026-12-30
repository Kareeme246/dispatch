package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

func seedMultiIssueProject(t *testing.T, linearURL string) string {
	t.Helper()
	baseDir := t.TempDir()
	cfg := config.DefaultConfig(baseDir)
	cfg.Linear.APIKey = "lin_test_key"
	cfg.Linear.APIURL = linearURL
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	_, err = st.UpsertProject(model.Project{
		Name:      "app",
		LocalPath: baseDir,
		Owner:     "acme",
		Repo:      "app",
		GitHost:   "github.com",
		Sources:   map[string]string{model.SourceLinear: "OFF"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return baseDir
}

func fakeMultiLinearServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		id, _ := body.Variables["id"].(string)
		if id == "" {
			id = "OFF-19"
		}
		resp := map[string]any{
			"data": map[string]any{
				"issue": map[string]any{
					"id":          "uuid-" + id,
					"identifier":  id,
					"title":       "Linear title " + id,
					"description": "Body for " + id,
					"url":         "https://linear.app/off/issue/" + id,
					"createdAt":   "2026-12-20T00:00:00Z",
					"state":       map[string]any{"name": "Todo", "type": "unstarted"},
					"creator":     map[string]any{"name": "Alice"},
					"labels":      map[string]any{"nodes": []any{}},
					"comments":    map[string]any{"nodes": []any{}},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
}

func TestRunStartMultiIssueRepeatedCommaCrossSourceAndLsInspect(t *testing.T) {
	srv := fakeMultiLinearServer(t)
	defer srv.Close()

	baseDir := seedMultiIssueProject(t, srv.URL)
	runner := newFakeRunner()
	runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "gh-axi" && len(args) >= 3 && args[0] == "issue" && args[1] == "view" {
			return []byte("issue:\n  number: " + args[2] + "\n  title: \"GH issue " + args[2] + "\"\n  state: OPEN\n  body: \"GitHub body\"\n"), nil, nil
		}
		return runner.defaultHandle(dir, name, args)
	}

	code, out, _ := runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "app",
		"--issue", "linear:OFF-19",
		"--issue", "linear:OFF-20",
		"--harness", "claude",
		"--no-daemon",
	)
	if code != 0 {
		t.Fatalf("repeated --issue start failed (%d): %s", code, out)
	}
	for _, want := range []string{"issue: OFF-19", "issues: linear:OFF-19, linear:OFF-20", "issues[2]{source,id,title}"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in run start output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "app",
		"--issue", "linear:OFF-21,github:42",
		"--harness", "claude",
		"--no-daemon",
		"--json",
	)
	if code != 0 {
		t.Fatalf("comma cross-source --issue start failed (%d): %s", code, out)
	}
	var started model.Run
	if err := json.Unmarshal([]byte(out), &started); err != nil {
		t.Fatalf("unmarshal started run: %v\n%s", err, out)
	}
	if len(started.Issues) != 2 || started.Issues[0].Source != "linear" || started.Issues[0].ID != "OFF-21" || started.Issues[1].Source != "github" || started.Issues[1].ID != "42" {
		t.Fatalf("unexpected started.Issues: %+v", started.Issues)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "ls")
	if code != 0 {
		t.Fatalf("run ls failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "OFF-19 +1") || !strings.Contains(out, "OFF-21 +1") {
		t.Fatalf("expected multi-issue badges in run ls:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "inspect", started.ID)
	if code != 0 {
		t.Fatalf("run inspect failed (%d): %s", code, out)
	}
	for _, want := range []string{"issues: linear:OFF-21, github:42", "issues[2]{source,id,title}", "linear,OFF-21", "github,42"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in run inspect output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil,
		"run", "start",
		"--project", "app",
		"--issue", "linear:",
		"--harness", "claude",
		"--no-daemon",
	)
	if code == 0 || !strings.Contains(out, "invalid issue") {
		t.Fatalf("expected usage error for malformed source:id (%d):\n%s", code, out)
	}
}
