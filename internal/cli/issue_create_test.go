package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

func fakeLinearCreateServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "test-linear-key" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"errors":[{"message":"Authentication required","extensions":{"code":"AUTHENTICATION_ERROR"}}]}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.Unmarshal(body, &req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "DispatchTeamCreateMeta"):
			_, _ = io.WriteString(w, `{"data":{"teams":{"nodes":[{"id":"team-1","key":"ENG","name":"Engineering","labels":{"nodes":[{"id":"lbl-feat","name":"Feature"}]}}]},"issueLabels":{"nodes":[{"id":"lbl-bug","name":"Bug"}]}}}`)
		case strings.Contains(req.Query, "DispatchTeam"):
			_, _ = io.WriteString(w, `{"data":{"teams":{"nodes":[{"id":"team-1","key":"ENG","name":"Engineering"}]}}}`)
		case strings.Contains(req.Query, "DispatchIssueCreate"):
			_, _ = io.WriteString(w, `{"data":{"issueCreate":{"success":true,"issue":{"identifier":"ENG-99","title":"CLI Linear issue","url":"https://linear.app/acme/issue/ENG-99","createdAt":"2026-12-21T12:00:00Z","description":"Body from file","state":{"name":"Todo","type":"unstarted"},"creator":{"name":"Ana","displayName":"ana"},"labels":{"nodes":[{"name":"Feature"}]}}}}}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"errors":[{"message":"unexpected query"}]}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestIssueCreateCLI(t *testing.T) {
	baseDir := t.TempDir()
	srv := fakeLinearCreateServer(t)
	cfg := "linear:\n  api_key: test-linear-key\n  api_url: " + srv.URL + "\n"
	if err := os.WriteFile(filepath.Join(baseDir, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	repoDir := filepath.Join(t.TempDir(), "demo-app")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner()
	runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
		if name == "gh-axi" && len(args) >= 2 && args[0] == "issue" && args[1] == "create" {
			return []byte("issue:\n  number: 55\n  title: GitHub bug\n  state: open\n  url: https://github.com/acme/demo-app/issues/55\n"), nil, nil
		}
		return runner.defaultHandle(dir, name, args)
	}

	if code, out, errOut := runCLI(t, baseDir, runner, nil, "project", "add", repoDir); code != 0 {
		t.Fatalf("project add failed (%d): %s %s", code, out, errOut)
	}

	t.Run("github create and schema", func(t *testing.T) {
		code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "create", "--project", "demo-app", "--schema", "--json")
		if code != 0 {
			t.Fatalf("schema failed (%d): %s", code, out)
		}
		var schema issues.CreateSchema
		if err := json.Unmarshal([]byte(out), &schema); err != nil {
			t.Fatalf("invalid schema json: %v\n%s", err, out)
		}
		if schema.SchemaVersion != 1 || schema.Source != "github" || len(schema.Fields) < 2 {
			t.Fatalf("unexpected github schema: %+v", schema)
		}

		code, out, errOut := runCLI(t, baseDir, runner, nil, "issue", "create",
			"--project", "demo-app",
			"--title", "GitHub bug",
			"--body", "Repro steps",
			"--label", "bug",
			"--assignee", "octocat",
		)
		if code != 0 {
			t.Fatalf("github issue create failed (%d):\n%s%s", code, out, errOut)
		}
		for _, want := range []string{
			"id: 55",
			"source: github",
			"title: GitHub bug",
			"dispatch run start --project demo-app --issue 55 --source github --harness claude",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("expected %q in output:\n%s", want, out)
			}
		}
	})

	t.Run("linear create with body-file and ambiguous multi-source prompt", func(t *testing.T) {
		if code, out, _ := runCLI(t, baseDir, runner, nil, "project", "set", "demo-app", "--source", "linear=ENG"); code != 0 {
			t.Fatalf("project set linear failed (%d): %s", code, out)
		}

		if code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "create", "--project", "demo-app", "--title", "Ambiguous"); code != 2 || !strings.Contains(out, "multiple creatable issue sources") {
			t.Fatalf("expected ambiguous source usage error (2), got (%d):\n%s", code, out)
		}

		code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "create", "--project", "demo-app", "--source", "linear", "--schema")
		if code != 0 || !strings.Contains(out, "schema_version: 1") || !strings.Contains(out, "priority") || !strings.Contains(out, "Feature") {
			t.Fatalf("unexpected linear schema output (%d):\n%s", code, out)
		}

		bodyFile := filepath.Join(t.TempDir(), "body.md")
		if err := os.WriteFile(bodyFile, []byte("Body from file"), 0o600); err != nil {
			t.Fatal(err)
		}

		code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "create",
			"--project", "demo-app",
			"--source", "linear",
			"--title", "CLI Linear issue",
			"--body-file", bodyFile,
			"--priority", "high",
			"--label", "Feature",
			"--json",
		)
		if code != 0 {
			t.Fatalf("linear issue create failed (%d):\n%s", code, out)
		}
		var detail model.IssueDetail
		if err := json.Unmarshal([]byte(out), &detail); err != nil {
			t.Fatalf("invalid issue json: %v\n%s", err, out)
		}
		if detail.ID != "ENG-99" || detail.Source != "linear" || detail.Body != "Body from file" {
			t.Fatalf("unexpected created linear issue: %+v", detail)
		}
	})

	t.Run("external connector create and schema", func(t *testing.T) {
		fixture, err := filepath.Abs(filepath.Join("..", "issues", "testdata", "connector.sh"))
		if err != nil {
			t.Fatal(err)
		}
		if code, out, _ := runCLI(t, baseDir, runner, nil, "connector", "add", "tracker", "--command", fixture); code != 0 {
			t.Fatalf("connector add failed (%d): %s", code, out)
		}
		if code, out, _ := runCLI(t, baseDir, runner, nil, "project", "set", "demo-app", "--source", "tracker=PROJ"); code != 0 {
			t.Fatalf("project set tracker failed (%d): %s", code, out)
		}

		code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "create",
			"--project", "demo-app",
			"--source", "tracker",
			"--title", "Tracker task",
			"--field", "severity=critical",
			"--field", "component=api",
			"--json",
		)
		if code != 0 {
			t.Fatalf("tracker create failed (%d):\n%s", code, out)
		}
		var detail model.IssueDetail
		if err := json.Unmarshal([]byte(out), &detail); err != nil {
			t.Fatalf("invalid tracker json: %v\n%s", err, out)
		}
		if detail.ID != "T-42" || detail.Source != "tracker" || detail.Title != "Created Issue" {
			t.Fatalf("unexpected tracker created issue: %+v", detail)
		}
	})

	t.Run("validation errors and cwd inference", func(t *testing.T) {
		if code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "create", "--project", "demo-app", "--source", "github"); code != 2 || !strings.Contains(out, "missing required flag --title") {
			t.Fatalf("expected missing title usage error, got (%d): %s", code, out)
		}
		if code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "create", "--project", "demo-app", "--source", "github", "--title", "x", "--body", "a", "--body-file", "b"); code != 2 || !strings.Contains(out, "either --body or --body-file") {
			t.Fatalf("expected body conflict usage error, got (%d): %s", code, out)
		}
		if code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "create", "--project", "demo-app", "--source", "github", "--title", "x", "--field", "badfield"); code != 2 || !strings.Contains(out, "invalid --field") {
			t.Fatalf("expected invalid --field usage error, got (%d): %s", code, out)
		}

		t.Chdir(repoDir)
		code, out, _ := runCLI(t, baseDir, runner, nil, "issue", "create", "--source", "github", "--schema", "--json")
		if code != 0 || !strings.Contains(out, `"source": "github"`) {
			t.Fatalf("expected cwd project inference to succeed (%d):\n%s", code, out)
		}
	})
}
