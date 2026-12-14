package issues

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

type fakeCall struct {
	dir  string
	name string
	args []string
}

type fakeRunner struct {
	calls    []fakeCall
	stdout   []byte
	stderr   []byte
	runErr   error
	lookPath map[string]string
}

func (f *fakeRunner) Run(_ context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	cp := append([]string(nil), args...)
	f.calls = append(f.calls, fakeCall{dir: dir, name: name, args: cp})
	return f.stdout, f.stderr, f.runErr
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	if p, ok := f.lookPath[file]; ok {
		return p, nil
	}
	return "", errors.New("not found")
}

func TestRegistryOrderAndLookup(t *testing.T) {
	runner := &fakeRunner{lookPath: map[string]string{"gh-axi": "/usr/local/bin/gh-axi"}}
	reg := NewDefaultRegistry(runner, config.DefaultConfig(""))

	all := reg.All()
	if len(all) != 2 {
		t.Fatalf("expected 2 providers, got %d", len(all))
	}
	if all[0].Name() != "github" || all[1].Name() != "linear" {
		t.Fatalf("unexpected provider order: %s, %s", all[0].Name(), all[1].Name())
	}

	gh, ok := reg.Get("github")
	if !ok || gh.Name() != "github" || !gh.Available() {
		t.Fatalf("expected available github provider, got ok=%v", ok)
	}
	lin, ok := reg.Get("linear")
	if !ok || lin.Name() != "linear" || lin.Available() {
		t.Fatalf("expected unavailable linear provider, got ok=%v", ok)
	}
	if _, ok := reg.Get("jira"); ok {
		t.Fatalf("expected unknown provider lookup to return false")
	}
}

func TestGitHubListTOONParsing(t *testing.T) {
	toon := strings.Join([]string{
		"count: 3 of 20 total",
		"issues[3]{number,title,state,author,created}:",
		`  231,"title with, comma",open,Moep90,5h ago`,
		`  230,"title with ""csv"" quotes, and comma",open,Alice,2d ago`,
		`  229,"title with \"toon\" quotes, too",closed,Pibomeister,5d ago`,
		"help[2]:",
		"  Run `gh-axi issue view <number>`",
		"  Run `gh-axi issue create`",
	}, "\n")

	runner := &fakeRunner{
		stdout:   []byte(toon),
		lookPath: map[string]string{"gh-axi": "/usr/local/bin/gh-axi"},
	}
	p := NewGitHubProvider(runner)
	project := model.Project{
		Name:    "dispatch",
		GitHost: "github.com",
		Owner:   "acme",
		Repo:    "dispatch",
	}

	got, err := p.List(context.Background(), project, "open", 20)
	if err != nil {
		t.Fatalf("List returned unexpected error: %v", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("expected 1 runner call, got %d", len(runner.calls))
	}
	wantArgs := []string{"issue", "list", "-R", "acme/dispatch", "--state", "open", "--limit", "20"}
	if runner.calls[0].name != "gh-axi" || !reflect.DeepEqual(runner.calls[0].args, wantArgs) {
		t.Fatalf("unexpected command: %s %v", runner.calls[0].name, runner.calls[0].args)
	}

	if len(got) != 3 {
		t.Fatalf("expected 3 issues, got %d", len(got))
	}
	if got[0].ID != "231" || got[0].Title != "title with, comma" || got[0].State != "open" || got[0].Author != "Moep90" || got[0].Created != "5h ago" {
		t.Fatalf("unexpected issue[0]: %+v", got[0])
	}
	if got[0].Source != "github" || got[0].Project != "dispatch" {
		t.Fatalf("unexpected metadata on issue[0]: %+v", got[0])
	}
	if got[1].ID != "230" || got[1].Title != `title with "csv" quotes, and comma` {
		t.Fatalf("unexpected issue[1]: %+v", got[1])
	}
	if got[2].ID != "229" || got[2].Title != `title with "toon" quotes, too` || got[2].State != "closed" {
		t.Fatalf("unexpected issue[2]: %+v", got[2])
	}
}

func TestGitHubListEmpty(t *testing.T) {
	cases := []string{
		"count: 0 of 0 total\nissues[0]: []\n",
		"count: 0 of 0 total\nissues[0]{number,title,state,author,created}: []\n",
		"issues: []\n",
	}
	project := model.Project{Name: "app", Owner: "org", Repo: "app"}
	for _, out := range cases {
		runner := &fakeRunner{stdout: []byte(out)}
		p := NewGitHubProvider(runner)
		got, err := p.List(context.Background(), project, "", 0)
		if err != nil {
			t.Fatalf("List failed for %q: %v", out, err)
		}
		if len(got) != 0 {
			t.Fatalf("expected 0 issues for %q, got %d", out, len(got))
		}
	}
}

func TestGitHubEnterpriseHostnameFlag(t *testing.T) {
	runner := &fakeRunner{
		stdout: []byte("issues[1]{number,title,state,author,created}:\n  7,Enterprise bug,open,dev,1h ago\n"),
	}
	p := NewGitHubProvider(runner)
	project := model.Project{
		Name:    "corp-app",
		GitHost: "github.corp.example",
		Owner:   "platform",
		Repo:    "corp-app",
	}

	got, err := p.List(context.Background(), project, "all", 10)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	wantListArgs := []string{"issue", "list", "-R", "platform/corp-app", "--state", "all", "--limit", "10", "--hostname", "github.corp.example"}
	if !reflect.DeepEqual(runner.calls[0].args, wantListArgs) {
		t.Fatalf("unexpected list args: got %v want %v", runner.calls[0].args, wantListArgs)
	}
	if len(got) != 1 || got[0].URL != "https://github.corp.example/platform/corp-app/issues/7" {
		t.Fatalf("unexpected enterprise issue: %+v", got)
	}

	runner.stdout = []byte("issue:\n  number: 7\n  title: Enterprise bug\n  state: open\n  author: dev\n  created: 1h ago\n  type: bug\n  body: \"line1\\nline2\"\ncomments: []\n")
	detail, err := p.Get(context.Background(), project, "7")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	wantGetArgs := []string{"issue", "view", "7", "-R", "platform/corp-app", "--comments", "--full", "--hostname", "github.corp.example"}
	if !reflect.DeepEqual(runner.calls[1].args, wantGetArgs) {
		t.Fatalf("unexpected view args: got %v want %v", runner.calls[1].args, wantGetArgs)
	}
	if detail.URL != "https://github.corp.example/platform/corp-app/issues/7" {
		t.Fatalf("unexpected detail URL: %s", detail.URL)
	}
}

func TestGitHubGetFullViewWithMultilineBodyAndComments(t *testing.T) {
	toon := strings.Join([]string{
		"issue:",
		"  number: 42",
		`  title: "Fix: parser edge case"`,
		"  state: open",
		"  author: alice",
		"  created: 3d ago",
		"  type: bug",
		`  body: "First line\n\nSecond line with \"quotes\"\n- bullet"`,
		"comments[2]{author,created,body}:",
		`  bob,2d ago,"Reproduced on v1.\n\nLogs: \"boom\""`,
		`  carol,1d ago,Looks straightforward to fix`,
		"help[1]:",
		"  Run `gh-axi issue comment 42`",
	}, "\n")

	runner := &fakeRunner{stdout: []byte(toon)}
	p := NewGitHubProvider(runner)
	project := model.Project{
		Name:    "dispatch",
		GitHost: "github.com",
		Owner:   "acme",
		Repo:    "dispatch",
	}

	detail, err := p.Get(context.Background(), project, "#42")
	if err != nil {
		t.Fatalf("Get returned error: %v", err)
	}
	wantArgs := []string{"issue", "view", "42", "-R", "acme/dispatch", "--comments", "--full"}
	if !reflect.DeepEqual(runner.calls[0].args, wantArgs) {
		t.Fatalf("unexpected args: got %v want %v", runner.calls[0].args, wantArgs)
	}
	if detail.ID != "42" || detail.Title != "Fix: parser edge case" || detail.State != "open" || detail.Author != "alice" || detail.Created != "3d ago" || detail.Type != "bug" {
		t.Fatalf("unexpected detail fields: %+v", detail)
	}
	wantBody := "First line\n\nSecond line with \"quotes\"\n- bullet"
	if detail.Body != wantBody {
		t.Fatalf("unexpected body:\ngot:  %q\nwant: %q", detail.Body, wantBody)
	}
	if len(detail.Comments) != 2 {
		t.Fatalf("expected 2 comments, got %d", len(detail.Comments))
	}
	if detail.Comments[0].Author != "bob" || detail.Comments[0].Created != "2d ago" || detail.Comments[0].Body != "Reproduced on v1.\n\nLogs: \"boom\"" {
		t.Fatalf("unexpected comment[0]: %+v", detail.Comments[0])
	}
	if detail.Comments[1].Author != "carol" || detail.Comments[1].Created != "1d ago" || detail.Comments[1].Body != "Looks straightforward to fix" {
		t.Fatalf("unexpected comment[1]: %+v", detail.Comments[1])
	}
}

func TestGitHubGetNestedComments(t *testing.T) {
	toon := strings.Join([]string{
		"issue:",
		"  number: 99",
		"  title: Nested comments test",
		"  state: open",
		"  author: dave",
		"  created: 1d ago",
		"  type: none",
		`  body: "Body text"`,
		"comments[2]:",
		"  - author: eve",
		"    created: 12h ago",
		`    body: "Line A\nLine B"`,
		"  - author: frank",
		"    created: 2h ago",
		"    body: Approved",
	}, "\n")

	runner := &fakeRunner{stdout: []byte(toon)}
	p := NewGitHubProvider(runner)
	project := model.Project{Name: "repo", Owner: "org", Repo: "repo"}

	detail, err := p.Get(context.Background(), project, "99")
	if err != nil {
		t.Fatalf("Get returned error: %v", err)
	}
	if len(detail.Comments) != 2 {
		t.Fatalf("expected 2 comments, got %d", len(detail.Comments))
	}
	if detail.Comments[0].Author != "eve" || detail.Comments[0].Body != "Line A\nLine B" {
		t.Fatalf("unexpected comment[0]: %+v", detail.Comments[0])
	}
	if detail.Comments[1].Author != "frank" || detail.Comments[1].Body != "Approved" {
		t.Fatalf("unexpected comment[1]: %+v", detail.Comments[1])
	}
}

func TestGitHubMissingOwnerOrRepo(t *testing.T) {
	runner := &fakeRunner{}
	p := NewGitHubProvider(runner)

	if _, err := p.List(context.Background(), model.Project{Name: "local-only"}, "open", 10); err == nil {
		t.Fatalf("expected error for missing owner/repo on List")
	}
	if _, err := p.Get(context.Background(), model.Project{Name: "local-only", Owner: "acme"}, "1"); err == nil {
		t.Fatalf("expected error for missing repo on Get")
	}
	if len(runner.calls) != 0 {
		t.Fatalf("expected no command executions on validation error, got %d", len(runner.calls))
	}
}

func TestLinearProviderStub(t *testing.T) {
	p := NewLinearProvider(config.LinearConfig{})
	if p.Name() != "linear" {
		t.Fatalf("expected name linear, got %q", p.Name())
	}
	if p.Available() {
		t.Fatalf("expected linear provider unavailable by default")
	}
	wantNote := "Phase 2: Linear provider interface ready (configure linear.enabled in ~/.dispatch/config.yaml)"
	if p.StatusNote() != wantNote {
		t.Fatalf("unexpected status note: got %q want %q", p.StatusNote(), wantNote)
	}
	list, err := p.List(context.Background(), model.Project{Name: "app"}, "open", 10)
	if err != nil {
		t.Fatalf("expected nil error from Linear List, got %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("expected empty list from Linear List, got %d", len(list))
	}
	if _, err := p.Get(context.Background(), model.Project{Name: "app"}, "ENG-123"); err == nil {
		t.Fatalf("expected error from Linear Get")
	}

	enabled := NewLinearProvider(config.LinearConfig{Enabled: true})
	if !enabled.Available() {
		t.Fatalf("expected linear provider available when enabled")
	}
}
