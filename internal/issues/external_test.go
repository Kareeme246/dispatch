package issues

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func fixturePath(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("testdata", "connector.sh"))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func newFixture(t *testing.T, name string, spec config.ConnectorConfig) (*ExternalProvider, string) {
	t.Helper()
	capture := t.TempDir()
	if spec.Command == "" {
		spec.Command = fixturePath(t)
	}
	if spec.Env == nil {
		spec.Env = map[string]string{}
	}
	spec.Env["CAPTURE_DIR"] = capture
	ext, err := NewExternalProvider(name, spec)
	if err != nil {
		t.Fatalf("new external provider: %v", err)
	}
	return ext, capture
}

func readCapture(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(data)
}

var trackerProject = model.Project{Name: "app", Owner: "acme", Repo: "app", GitHost: "github.com", Sources: map[string]string{"tracker": "PROJ"}}

func TestExternalConnectorListsThroughTheGuard(t *testing.T) {
	t.Setenv("DISPATCH_TEST_SECRET", "do-not-leak")
	t.Setenv("PASSED_TOKEN", "shared-on-purpose")
	ext, capture := newFixture(t, "tracker", config.ConnectorConfig{PassEnv: []string{"PASSED_TOKEN"}, Args: []string{"--site", "acme"}})
	p, ok := NewRegistry(ext).Get("tracker")
	if !ok || !p.Available() || !p.Enabled(trackerProject) {
		t.Fatalf("expected an available, enabled tracker connector: %s", p.StatusNote())
	}

	items, err := p.List(context.Background(), trackerProject, "open", 10)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("expected the flag-like ID to be dropped and 3 issues kept, got %+v", items)
	}
	first := items[0]
	if first.ID != "T-1" || first.Title != "Red title" || first.Source != "tracker" || first.Project != "app" {
		t.Fatalf("expected escapes stripped and source/project forced, got %+v", first)
	}
	if strings.Join(first.Labels, ",") != "bug,evil" || first.URL != "https://tracker.example/T-1" {
		t.Fatalf("unexpected labels or url: %+v", first)
	}
	if items[1].URL != "" || items[2].URL != "" || items[2].Title != "multi line title" {
		t.Fatalf("expected non-http URLs dropped and titles flattened, got %+v %+v", items[1], items[2])
	}
	if p.DisplayName() != "Tracker" {
		t.Fatalf("expected a sanitized display name, got %q", p.DisplayName())
	}

	req := readCapture(t, capture, "list.json")
	for _, want := range []string{`"protocol":1`, `"operation":"list"`, `"scope":"PROJ"`, `"repo":"acme/app"`, `"limit":10`} {
		if !strings.Contains(req, want) {
			t.Errorf("list request missing %s: %s", want, req)
		}
	}
	if args := readCapture(t, capture, "list.args"); args != "--site\nacme\nlist\n" {
		t.Errorf("expected configured args then the operation, got %q", args)
	}
	env := readCapture(t, capture, "list.env")
	if strings.Contains(env, "do-not-leak") {
		t.Errorf("connector received an environment variable it was not given:\n%s", env)
	}
	for _, want := range []string{"PASSED_TOKEN=shared-on-purpose", "DISPATCH_CONNECTOR_PROTOCOL=1", "DISPATCH_CONNECTOR_NAME=tracker"} {
		if !strings.Contains(env, want) {
			t.Errorf("connector env missing %s", want)
		}
	}
}

func TestExternalConnectorGetStateAndScope(t *testing.T) {
	ext, capture := newFixture(t, "tracker", config.ConnectorConfig{})
	p, _ := NewRegistry(ext).Get("tracker")
	ctx := context.Background()

	detail, err := p.Get(ctx, trackerProject, "T-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if detail.Body != "Steps:\n1. run it\ndone" || len(detail.Comments) != 1 || detail.Comments[0].Author != "bo" {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	if args := readCapture(t, capture, "get.args"); args != "get\n" {
		t.Fatalf("issue IDs must travel on stdin, not argv; got args %q", args)
	}
	if req := readCapture(t, capture, "get.json"); !strings.Contains(req, `"id":"T-1"`) {
		t.Fatalf("expected the ID in the JSON request, got %s", req)
	}

	if _, err := p.Get(ctx, trackerProject, "--exec=boom"); err == nil {
		t.Fatal("expected a flag-like issue ID to be rejected")
	}

	closed, err := p.IssueClosed(ctx, trackerProject, "T-1")
	if err != nil || !closed {
		t.Fatalf("expected the state operation to report closed, got %v %v", closed, err)
	}
	scope, err := p.ValidateScope(ctx, "proj")
	if err != nil || scope != "PROJ" {
		t.Fatalf("expected the connector to canonicalize the scope, got %q %v", scope, err)
	}
	if _, err := p.ValidateScope(ctx, "bad\x1bscope"); err == nil {
		t.Fatal("expected a scope with control characters to be rejected")
	}
}

func TestExternalConnectorFailures(t *testing.T) {
	cases := []struct {
		mode    string
		timeout string
		want    string
		notWant string
	}{
		{mode: "hang", timeout: "300ms", want: "timed out after 300ms"},
		{mode: "flood", want: "output exceeded"},
		{mode: "crash", want: "tracker token expired", notWant: "warming up"},
		{mode: "refuse", want: "scope NOPE does not exist"},
		{mode: "future", want: "speaks protocol 2"},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			ext, _ := newFixture(t, "tracker", config.ConnectorConfig{Env: map[string]string{"MODE": tc.mode}, Timeout: tc.timeout})
			start := time.Now()
			_, err := ext.Describe(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
			if tc.notWant != "" && strings.Contains(err.Error(), tc.notWant) {
				t.Fatalf("expected only the last stderr line, got %v", err)
			}
			if time.Since(start) > 10*time.Second {
				t.Fatalf("connector call was not cut off in time: %s", time.Since(start))
			}
		})
	}
}

func TestExternalConnectorRejectsUnsafeSetups(t *testing.T) {
	dir := t.TempDir()
	unsafe := filepath.Join(dir, "connector.sh")
	data, err := os.ReadFile(fixturePath(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unsafe, data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unsafe, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveConnectorCommand(unsafe); err == nil || !strings.Contains(err.Error(), "world-writable") {
		t.Fatalf("expected a world-writable connector to be refused, got %v", err)
	}
	ext, err := NewExternalProvider("tracker", config.ConnectorConfig{Command: unsafe})
	if err != nil {
		t.Fatal(err)
	}
	if ext.Available() || !strings.Contains(ext.StatusNote(), "world-writable") {
		t.Fatalf("expected an unavailable connector explaining why, got %q", ext.StatusNote())
	}
	if _, err := ext.Describe(context.Background()); err == nil {
		t.Fatal("expected calls to a world-writable connector to fail")
	}

	if _, err := ResolveConnectorCommand("./connector.sh"); err == nil {
		t.Fatal("expected a relative path to be refused")
	}
	for _, command := range []string{"connector.sh", "./connector.sh", "~/connector.sh"} {
		if _, err := NewExternalProvider("tracker", config.ConnectorConfig{Command: command}); err == nil {
			t.Errorf("expected configured command %q to be refused until it is pinned to an absolute path", command)
		}
	}
	for _, name := range []string{"github", "linear", "Bad_Name", "x", "-lead", "trail-", strings.Repeat("a", 33)} {
		if _, err := NewExternalProvider(name, config.ConnectorConfig{Command: fixturePath(t)}); err == nil {
			t.Errorf("expected connector name %q to be refused", name)
		}
	}
	if _, err := NewExternalProvider("tracker", config.ConnectorConfig{Command: fixturePath(t), Env: map[string]string{"BAD-NAME": "x"}}); err == nil {
		t.Error("expected an invalid env name to be refused")
	}
	if _, err := NewExternalProvider("tracker", config.ConnectorConfig{Command: fixturePath(t), PassEnv: []string{"A=B"}}); err == nil {
		t.Error("expected an invalid pass_env name to be refused")
	}
}

func TestDefaultRegistryLoadsConfiguredConnectors(t *testing.T) {
	t.Setenv(config.LinearAPIKeyEnv, "")
	cfg := config.DefaultConfig(t.TempDir())
	cfg.Connectors = map[string]config.ConnectorConfig{
		"tracker": {Command: fixturePath(t)},
		"linear":  {Command: fixturePath(t)},
		"broken":  {Command: ""},
		"bare":    {Command: "sh"},
	}
	reg := NewDefaultRegistry(&fakeRunner{}, cfg, nil)
	if strings.Join(reg.Names(), ",") != "github,linear,dispatch,tracker" {
		t.Fatalf("expected built-ins first and invalid connectors skipped, got %v", reg.Names())
	}
	problems := strings.Join(reg.Problems(), "\n")
	if !strings.Contains(problems, `"broken"`) || !strings.Contains(problems, `"linear"`) || !strings.Contains(problems, `"bare"`) {
		t.Fatalf("expected skipped connectors to be reported, got %q", problems)
	}
}

func TestResolvePicksTheSourceFromTheID(t *testing.T) {
	t.Setenv(config.LinearAPIKeyEnv, "")
	tracker, _ := newFixture(t, "tracker", config.ConnectorConfig{})
	twin, _ := newFixture(t, "twin", config.ConnectorConfig{})
	reg := NewRegistry(NewGitHubProvider(&fakeRunner{}), NewLinearProvider(nil), tracker)
	proj := trackerProject.WithSource(model.SourceLinear, "ENG").WithSource("tracker", "T")
	if _, err := reg.Resolve(trackerProject.WithSource(model.SourceLinear, "ENG"), "", "T-12"); !errors.Is(err, ErrAmbiguousID) {
		t.Errorf("expected T-12 to be ambiguous when no scope prefixes it, got %v", err)
	}

	for id, want := range map[string]string{"42": "github", "#42": "github", "ENG-7": "linear", "eng-7": "linear", "T-12": "tracker"} {
		p, err := reg.Resolve(proj, "", id)
		if err != nil || p.Name() != want {
			t.Errorf("Resolve(%q) = %v, %v; want %s", id, p, err, want)
		}
	}
	if p, err := reg.Resolve(proj, "Linear", "42"); err != nil || p.Name() != "linear" {
		t.Errorf("expected an explicit source to win, got %v %v", p, err)
	}
	if _, err := reg.Resolve(proj, "jira", "1"); !errors.Is(err, ErrUnknownSource) {
		t.Errorf("expected an unknown source error, got %v", err)
	}
	if _, err := reg.Resolve(proj, "", "--help"); !errors.Is(err, ErrUnresolvedID) {
		t.Errorf("expected a flag-like ID to match nothing, got %v", err)
	}

	both := NewRegistry(tracker, twin)
	twinProj := trackerProject.WithSource("twin", "")
	if _, err := both.Resolve(twinProj, "", "T-1"); !errors.Is(err, ErrAmbiguousID) {
		t.Errorf("expected an ambiguous ID error, got %v", err)
	}
	if p, err := both.Resolve(trackerProject, "", "T-1"); err != nil || p.Name() != "tracker" {
		t.Errorf("expected the project's enabled source to break the tie, got %v %v", p, err)
	}
}

func TestResolveOnlyProbesUnusedConnectorsAsAFallback(t *testing.T) {
	unused, capture := newFixture(t, "jira", config.ConnectorConfig{})
	reg := NewRegistry(NewGitHubProvider(&fakeRunner{}), unused)
	ghOnly := model.Project{Name: "app", Owner: "acme", Repo: "app", GitHost: "github.com"}
	if p, err := reg.Resolve(ghOnly, "", "42"); err != nil || p.Name() != model.SourceGitHub {
		t.Fatalf("expected 42 to resolve to github, got %v %v", p, err)
	}
	if _, err := os.Stat(filepath.Join(capture, "describe.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected a connector the project does not use to stay unstarted, got %v", err)
	}
	if p, err := reg.Resolve(ghOnly, "", "T-7"); err != nil || p.Name() != "jira" {
		t.Fatalf("expected an ID no enabled source recognizes to fall back to other connectors, got %v %v", p, err)
	}
}
