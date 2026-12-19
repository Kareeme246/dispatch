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

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func init() {
	_ = os.Unsetenv(config.LinearAPIKeyEnv)
}

func fakeLinearServer(t *testing.T) *httptest.Server {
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
		case strings.Contains(req.Query, "DispatchTeam"):
			if key, _ := req.Variables["key"].(string); strings.EqualFold(key, "eng") {
				_, _ = io.WriteString(w, `{"data":{"teams":{"nodes":[{"key":"ENG","name":"Engineering"}]}}}`)
				return
			}
			_, _ = io.WriteString(w, `{"data":{"teams":{"nodes":[]}}}`)
		case strings.Contains(req.Query, "DispatchIssues"):
			_, _ = io.WriteString(w, `{"data":{"issues":{"nodes":[{"identifier":"ENG-12","title":"Fix login","url":"https://linear.app/acme/issue/ENG-12","createdAt":"2026-12-18T12:00:00Z","state":{"name":"Todo","type":"unstarted"},"creator":{"name":"Ana","displayName":"ana"},"labels":{"nodes":[]}}]}}}`)
		case strings.Contains(req.Query, "DispatchIssue("):
			_, _ = io.WriteString(w, `{"data":{"issue":{"identifier":"ENG-12","title":"Fix login","url":"https://linear.app/acme/issue/ENG-12","createdAt":"2026-12-18T12:00:00Z","description":"Login fails on Safari","state":{"name":"Todo","type":"unstarted"},"creator":{"name":"Ana","displayName":"ana"},"labels":{"nodes":[]},"comments":{"nodes":[{"body":"Repro attached","createdAt":"2026-12-18T13:00:00Z","user":{"name":"Bo","displayName":"bo"}}]}}}}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"errors":[{"message":"unexpected query"}]}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func setupSourcesProject(t *testing.T, extraConfig string) (string, *fakeRunner) {
	t.Helper()
	baseDir := t.TempDir()
	srv := fakeLinearServer(t)
	cfg := "linear:\n  api_key: test-linear-key\n  api_url: " + srv.URL + "\n" + extraConfig
	if err := os.WriteFile(filepath.Join(baseDir, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	repoDir := filepath.Join(t.TempDir(), "demo-app")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner()
	if code, out, errOut := runCLI(t, baseDir, runner, nil, "project", "add", repoDir); code != 0 {
		t.Fatalf("project add failed (%d): %s %s", code, out, errOut)
	}
	return baseDir, runner
}

func TestLinearIssuesFromTheCLI(t *testing.T) {
	baseDir, runner := setupSourcesProject(t, "")

	code, out, errOut := runCLI(t, baseDir, runner, nil, "project", "set", "demo-app", "--source", "linear=eng")
	if code != 0 || !strings.Contains(out, "sources: linear=ENG") {
		t.Fatalf("expected the team key to be checked and canonicalized (%d):\n%s%s", code, out, errOut)
	}
	if code, out, _ = runCLI(t, baseDir, runner, nil, "project", "set", "demo-app", "--source", "linear=NOPE"); code == 0 || !strings.Contains(out, "no Linear team") {
		t.Fatalf("expected an unknown team to be refused (%d):\n%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "ls", "--project", "demo-app", "--source", "linear")
	if code != 0 || !strings.Contains(out, "ENG-12,linear,Todo,Fix login,ana") {
		t.Fatalf("expected Linear issues (%d):\n%s", code, out)
	}
	if !strings.Contains(out, "dispatch issue view ENG-12 --project demo-app --source linear") {
		t.Fatalf("expected a hint that names the Linear source:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "view", "ENG-12", "--project", "demo-app")
	if code != 0 || !strings.Contains(out, "source: linear") || !strings.Contains(out, "Login fails on Safari") || !strings.Contains(out, "Repro attached") {
		t.Fatalf("expected the source to be inferred from the ID (%d):\n%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "start", "--project", "demo-app", "--issue", "ENG-12", "--harness", "claude", "--no-daemon", "--json")
	if code != 0 {
		t.Fatalf("run start failed (%d): %s", code, out)
	}
	var run model.Run
	if err := json.Unmarshal([]byte(out), &run); err != nil {
		t.Fatalf("invalid run json: %v\n%s", err, out)
	}
	if run.Source != "linear" || run.IssueID != "ENG-12" || run.IssueTitle != "Fix login" {
		t.Fatalf("expected a Linear run with the fetched title, got %+v", run)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "run", "start", "--project", "demo-app", "--issue", "--web", "--harness", "claude", "--no-daemon")
	if code == 0 {
		t.Fatalf("expected a flag-like issue ID to be refused:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "project", "set", "demo-app", "--unset-source", "linear")
	if code != 0 || strings.Contains(out, "sources:") {
		t.Fatalf("expected the Linear source to be removed (%d):\n%s", code, out)
	}
	if code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "ls", "--project", "demo-app", "--source", "linear"); code == 0 || !strings.Contains(out, "does not use Linear issues") {
		t.Fatalf("expected a hint to enable Linear (%d):\n%s", code, out)
	}
	if code, out, _ = runCLI(t, baseDir, runner, nil, "project", "set", "demo-app", "--source", "github=x"); code == 0 {
		t.Fatalf("expected github to be refused as a --source:\n%s", out)
	}
}

func TestExternalConnectorLifecycleFromTheCLI(t *testing.T) {
	baseDir, runner := setupSourcesProject(t, "")
	fixture, err := filepath.Abs(filepath.Join("..", "issues", "testdata", "connector.sh"))
	if err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"connector", "add", "github", "--command", fixture},
		{"connector", "add", "Bad_Name", "--command", fixture},
		{"connector", "add", "tracker", "--command", "./connector.sh"},
		{"connector", "add", "tracker"},
		{"connector", "add", "tracker", "--command", fixture, "--env", "NOEQUALS"},
		{"connector", "add", "tracker", "--command", fixture, "--env", "MODE=future"},
	} {
		if code, out, _ := runCLI(t, baseDir, runner, nil, args...); code == 0 {
			t.Errorf("expected %v to be refused:\n%s", args, out)
		}
	}

	code, out, errOut := runCLI(t, baseDir, runner, nil, "connector", "add", "tracker", "--command", fixture, "--pass-env", "TRACKER_TOKEN")
	if code != 0 || !strings.Contains(out, "capabilities: get,list,scope,state") {
		t.Fatalf("connector add failed (%d):\n%s%s", code, out, errOut)
	}
	cfgPath := filepath.Join(baseDir, "config.yaml")
	if info, err := os.Stat(cfgPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected config.yaml to be private (0600), got %v %v", info.Mode().Perm(), err)
	}
	saved, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(saved), "command: "+fixture) || !strings.Contains(string(saved), "api_key: test-linear-key") {
		t.Fatalf("expected the pinned command and existing settings in config.yaml:\n%s", saved)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "connector", "ls", "--json")
	var statuses []connectorStatus
	if code != 0 || json.Unmarshal([]byte(out), &statuses) != nil || len(statuses) != 3 {
		t.Fatalf("unexpected connector ls (%d):\n%s", code, out)
	}
	if st := statuses[2]; st.Name != "tracker" || st.Kind != "external" || st.Status != "ready" || st.DisplayName != "Tracker" {
		t.Fatalf("unexpected tracker status: %+v", st)
	}
	if strings.Contains(out, "test-linear-key") {
		t.Fatalf("connector ls must not print secrets:\n%s", out)
	}

	if code, out, _ = runCLI(t, baseDir, runner, nil, "project", "set", "demo-app", "--source", "tracker=proj"); code != 0 || !strings.Contains(out, "sources: tracker=PROJ") {
		t.Fatalf("expected the connector to canonicalize the scope (%d):\n%s", code, out)
	}
	code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "ls", "--project", "demo-app", "--source", "tracker", "--json")
	var listed []model.Issue
	if code != 0 || json.Unmarshal([]byte(out), &listed) != nil || len(listed) != 3 || listed[0].Title != "Red title" || listed[0].Source != "tracker" {
		t.Fatalf("expected sanitized tracker issues (%d):\n%s", code, out)
	}
	if code, out, _ = runCLI(t, baseDir, runner, nil, "issue", "view", "T-1", "--project", "demo-app"); code != 0 || !strings.Contains(out, "source: tracker") {
		t.Fatalf("expected T-1 to resolve to the tracker connector (%d):\n%s", code, out)
	}

	if code, out, _ = runCLI(t, baseDir, runner, nil, "doctor", "--json"); !strings.Contains(out, `"name": "tracker"`) && !strings.Contains(out, `"name":"tracker"`) {
		t.Fatalf("expected doctor to report connectors (%d):\n%s", code, out)
	}

	if code, out, _ = runCLI(t, baseDir, runner, nil, "connector", "remove", "tracker"); code != 0 {
		t.Fatalf("connector remove failed (%d): %s", code, out)
	}
	if code, out, _ = runCLI(t, baseDir, runner, nil, "connector", "remove", "linear"); code == 0 {
		t.Fatalf("expected built-in connectors to be irremovable:\n%s", out)
	}
}
