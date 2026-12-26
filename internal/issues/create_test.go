package issues

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

type readOnlyProvider struct {
	name string
}

func (r *readOnlyProvider) Name() string               { return r.name }
func (r *readOnlyProvider) DisplayName() string        { return "Read Only" }
func (r *readOnlyProvider) Available() bool            { return true }
func (r *readOnlyProvider) StatusNote() string         { return "ready" }
func (r *readOnlyProvider) Enabled(model.Project) bool { return true }
func (r *readOnlyProvider) MatchesID(string) bool      { return false }
func (r *readOnlyProvider) List(context.Context, model.Project, string, int) ([]model.Issue, error) {
	return nil, nil
}
func (r *readOnlyProvider) Get(context.Context, model.Project, string) (*model.IssueDetail, error) {
	return nil, ErrUnsupported
}
func (r *readOnlyProvider) IssueClosed(context.Context, model.Project, string) (bool, error) {
	return false, ErrUnsupported
}
func (r *readOnlyProvider) ValidateScope(_ context.Context, s string) (string, error) { return s, nil }

type mockCreatorProvider struct {
	readOnlyProvider
	schema    CreateSchema
	schemaErr error
	created   *model.IssueDetail
	createErr error
	lastReq   CreateIssueRequest
}

func (m *mockCreatorProvider) CreateSchema(context.Context, model.Project) (CreateSchema, error) {
	return m.schema, m.schemaErr
}

func (m *mockCreatorProvider) Create(_ context.Context, _ model.Project, req CreateIssueRequest) (*model.IssueDetail, error) {
	m.lastReq = req
	return m.created, m.createErr
}

func TestCreateGuardSanitizesRequestSchemaAndResponse(t *testing.T) {
	ctx := context.Background()
	proj := model.Project{Name: "app"}

	ro := guard(&readOnlyProvider{name: "readonly"})
	if ProviderSupportsCreate(ctx, ro) {
		t.Fatal("expected read-only provider not to support create")
	}
	if _, err := ProviderCreateSchema(ctx, ro, proj); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for schema, got %v", err)
	}
	if _, err := CreateProjectIssue(ctx, ro, proj, CreateIssueRequest{Title: "Hi"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for create, got %v", err)
	}

	mock := &mockCreatorProvider{
		readOnlyProvider: readOnlyProvider{name: "custom"},
		schema: CreateSchema{
			SchemaVersion: CreateSchemaVersion,
			Source:        "spoofed",
			DisplayName:   "Spoofed",
			Fields: []CreateFieldSpec{
				{
					Key:         "severity",
					Label:       "Severity \x1b[31m!\x1b[0m",
					Type:        "select",
					Required:    true,
					Placeholder: "pick \x1b[2Jone",
					Options: []CreateFieldOption{
						{Value: "high", Label: "High \x1b[31m"},
						{Value: "high", Label: "Duplicate"},
					},
				},
				{Key: "BAD KEY", Label: "Dropped", Type: "text"},
				{Key: "unknown_type", Label: "", Type: "bogus"},
			},
		},
		created: &model.IssueDetail{
			Issue: model.Issue{
				ID:      "C-7",
				Title:   "\x1b]52;c;aGFjaw==\x07Clean \x1b[31mTitle\x1b[0m",
				State:   "open",
				Labels:  []string{"bug", "\u202ehidden"},
				URL:     "javascript:alert(1)",
				Source:  "github",
				Project: "other",
			},
			Body: "Hello\r\n\x1b[2JWorld\x00",
		},
	}
	guarded := guard(mock)

	schema, err := ProviderCreateSchema(ctx, guarded, proj)
	if err != nil {
		t.Fatalf("ProviderCreateSchema: %v", err)
	}
	if schema.Source != "custom" || schema.DisplayName != "Read Only" {
		t.Fatalf("expected forced source/display name, got %+v", schema)
	}
	if len(schema.Fields) != 2 {
		t.Fatalf("expected invalid field key dropped and 2 fields kept, got %+v", schema.Fields)
	}
	if schema.Fields[0].Label != "Severity !" || len(schema.Fields[0].Options) != 1 || schema.Fields[0].Options[0].Label != "High" {
		t.Fatalf("expected sanitized schema field and deduped options, got %+v", schema.Fields[0])
	}
	if schema.Fields[1].Type != FieldTypeText || schema.Fields[1].Label != "unknown_type" {
		t.Fatalf("expected unknown field type normalized to text, got %+v", schema.Fields[1])
	}

	detail, err := CreateProjectIssue(ctx, guarded, proj, CreateIssueRequest{
		Title:     "  Fix \x1b[31mbug\x1b[0m\nnow  ",
		Body:      "Line 1\r\n\x1b[2JLine 2\x00",
		Labels:    []string{"bug", "BUG", "ui\x1b[31m"},
		Priority:  " high ",
		Assignees: []string{"alice", "ALICE"},
		Fields:    map[string]string{"severity": "high\x1b[0m"},
	})
	if err != nil {
		t.Fatalf("CreateProjectIssue: %v", err)
	}
	if mock.lastReq.Title != "Fix bug now" {
		t.Fatalf("expected sanitized request title, got %q", mock.lastReq.Title)
	}
	if mock.lastReq.Body != "Line 1\nLine 2" {
		t.Fatalf("expected sanitized request body, got %q", mock.lastReq.Body)
	}
	if !reflect.DeepEqual(mock.lastReq.Labels, []string{"bug", "ui"}) {
		t.Fatalf("expected deduped sanitized labels, got %v", mock.lastReq.Labels)
	}
	if !reflect.DeepEqual(mock.lastReq.Assignees, []string{"alice"}) {
		t.Fatalf("expected deduped sanitized assignees, got %v", mock.lastReq.Assignees)
	}
	if mock.lastReq.Fields["severity"] != "high" {
		t.Fatalf("expected sanitized custom field, got %+v", mock.lastReq.Fields)
	}
	if detail.Source != "custom" || detail.Project != "app" || detail.Title != "Clean Title" || detail.URL != "" || detail.Body != "Hello\nWorld" {
		t.Fatalf("expected sanitized detail with forced source/project, got %+v", detail)
	}
	if strings.Join(detail.Labels, ",") != "bug,hidden" {
		t.Fatalf("expected sanitized labels, got %v", detail.Labels)
	}

	if _, err := CreateProjectIssue(ctx, guarded, proj, CreateIssueRequest{Title: "   "}); err == nil {
		t.Fatal("expected empty title to fail")
	}
	if _, err := CreateProjectIssue(ctx, guarded, proj, CreateIssueRequest{Title: "ok", Fields: map[string]string{"Bad Key": "v"}}); err == nil {
		t.Fatal("expected invalid field key to fail")
	}
}

func TestGitHubCreate(t *testing.T) {
	ctx := context.Background()
	project := model.Project{
		Name:    "dispatch",
		GitHost: "github.corp.example",
		Owner:   "acme",
		Repo:    "dispatch",
	}

	t.Run("TOON output and safe flags", func(t *testing.T) {
		toon := strings.Join([]string{
			"issue:",
			"  number: 77",
			`  title: "--flag-like title"`,
			"  state: open",
			"  url: https://github.corp.example/acme/dispatch/issues/77",
			"  type: bug",
			"help[1]:",
			"  Run `gh-axi issue view 77`",
		}, "\n")
		runner := &fakeRunner{
			stdout:   []byte(toon),
			lookPath: map[string]string{"gh-axi": "/usr/local/bin/gh-axi"},
		}
		p := guard(NewGitHubProvider(runner))

		schema, err := ProviderCreateSchema(ctx, p, project)
		if err != nil {
			t.Fatalf("CreateSchema: %v", err)
		}
		if schema.SchemaVersion != 1 || schema.Source != "github" || len(schema.Fields) < 2 {
			t.Fatalf("unexpected GitHub schema: %+v", schema)
		}

		detail, err := CreateProjectIssue(ctx, p, project, CreateIssueRequest{
			Title:     "--flag-like title",
			Body:      "Steps:\n1. repro",
			Labels:    []string{"bug", "urgent"},
			Assignees: []string{"octocat"},
			Fields: map[string]string{
				"milestone": "v1.0",
				"type":      "bug",
			},
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		wantArgs := []string{
			"issue", "create",
			"-R", "acme/dispatch",
			"--title=--flag-like title",
			"--body=Steps:\n1. repro",
			"--label=bug",
			"--label=urgent",
			"--assignee=octocat",
			"--milestone=v1.0",
			"--type=bug",
			"--hostname", "github.corp.example",
		}
		if len(runner.calls) != 1 || !reflect.DeepEqual(runner.calls[0].args, wantArgs) {
			t.Fatalf("unexpected args:\ngot:  %v\nwant: %v", runner.calls[0].args, wantArgs)
		}
		if detail.ID != "77" || detail.Source != "github" || detail.Project != "dispatch" || detail.Type != "bug" || detail.Body != "Steps:\n1. repro" {
			t.Fatalf("unexpected created detail: %+v", detail)
		}
		if detail.URL != "https://github.corp.example/acme/dispatch/issues/77" {
			t.Fatalf("unexpected URL: %q", detail.URL)
		}
	})

	t.Run("plain URL fallback and empty body omits flag", func(t *testing.T) {
		runner := &fakeRunner{
			stdout: []byte("https://github.com/acme/dispatch/issues/88\n"),
		}
		p := guard(NewGitHubProvider(runner))
		ghProj := model.Project{Name: "dispatch", Owner: "acme", Repo: "dispatch", GitHost: "github.com"}
		detail, err := CreateProjectIssue(ctx, p, ghProj, CreateIssueRequest{Title: "Quick task"})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		wantArgs := []string{"issue", "create", "-R", "acme/dispatch", "--title=Quick task"}
		if !reflect.DeepEqual(runner.calls[0].args, wantArgs) {
			t.Fatalf("unexpected args: %v", runner.calls[0].args)
		}
		if detail.ID != "88" || detail.Title != "Quick task" || detail.State != "open" {
			t.Fatalf("unexpected detail: %+v", detail)
		}
	})

	t.Run("missing repo metadata", func(t *testing.T) {
		runner := &fakeRunner{}
		p := guard(NewGitHubProvider(runner))
		if _, err := CreateProjectIssue(ctx, p, model.Project{Name: "local"}, CreateIssueRequest{Title: "Hi"}); err == nil {
			t.Fatal("expected error for missing owner/repo")
		}
		if len(runner.calls) != 0 {
			t.Fatalf("expected no runner calls, got %d", len(runner.calls))
		}
	})
}

func TestLinearCreateAndSchema(t *testing.T) {
	ctx := context.Background()

	t.Run("team and project scope with priority labels and assignee", func(t *testing.T) {
		p, fake := newLinearForTest(t, "lin_api_secret", func(query string, _ map[string]any) (int, string) {
			switch {
			case strings.Contains(query, "DispatchProjects"):
				return http.StatusOK, `{"data":{"projects":{"nodes":[{"id":"proj-1","name":"Dispatch","slugId":"dispatch","state":"started","teams":{"nodes":[{"id":"team-1","key":"OFF","name":"Offline"}]}}]}}}`
			case strings.Contains(query, "DispatchTeamCreateMeta"):
				return http.StatusOK, `{"data":{"teams":{"nodes":[{"id":"team-1","key":"OFF","name":"Offline","labels":{"nodes":[{"id":"lbl-feat","name":"Feature"}]}}]},"issueLabels":{"nodes":[{"id":"lbl-bug","name":"Bug"}]}}}`
			case strings.Contains(query, "DispatchUsers"):
				return http.StatusOK, `{"data":{"users":{"nodes":[{"id":"usr-1","name":"Ana Lima","displayName":"ana","email":"ana@example.com","active":true}]}}}`
			case strings.Contains(query, "DispatchIssueCreate"):
				return http.StatusOK, `{"data":{"issueCreate":{"success":true,"issue":{"identifier":"OFF-25","title":"Create issues in editor","url":"https://linear.app/acme/issue/OFF-25","createdAt":"2026-12-19T12:00:00Z","description":"Full markdown body","state":{"name":"Todo","type":"unstarted"},"creator":{"name":"Ana Lima","displayName":"ana"},"labels":{"nodes":[{"name":"Feature"},{"name":"Bug"}]}}}}}`
			default:
				return http.StatusBadRequest, `{"errors":[{"message":"unexpected query"}]}`
			}
		})

		proj := model.Project{Name: "dispatch", Sources: map[string]string{"linear": "OFF/Dispatch"}}
		guarded := guard(p)

		schema, err := ProviderCreateSchema(ctx, guarded, proj)
		if err != nil {
			t.Fatalf("CreateSchema: %v", err)
		}
		if schema.SchemaVersion != 1 || schema.Source != "linear" {
			t.Fatalf("unexpected schema header: %+v", schema)
		}
		foundLabels := false
		for _, f := range schema.Fields {
			if f.Key == "labels" && len(f.Options) == 2 {
				foundLabels = true
			}
		}
		if !foundLabels {
			t.Fatalf("expected Linear CreateSchema to include fetched label options, got %+v", schema.Fields)
		}

		detail, err := CreateProjectIssue(ctx, guarded, proj, CreateIssueRequest{
			Title:     "Create issues in editor",
			Body:      "Full markdown body",
			Priority:  "high",
			Labels:    []string{"feature", "bug"},
			Assignees: []string{"ana"},
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if detail.ID != "OFF-25" || detail.Source != "linear" || detail.Project != "dispatch" || detail.Body != "Full markdown body" {
			t.Fatalf("unexpected created Linear issue: %+v", detail)
		}
		if strings.Join(detail.Labels, ",") != "Feature,Bug" {
			t.Fatalf("unexpected labels: %v", detail.Labels)
		}

		last := fake.calls[len(fake.calls)-1]
		if !strings.Contains(last.query, "mutation DispatchIssueCreate($input: IssueCreateInput!)") {
			t.Fatalf("expected issueCreate mutation, got %s", last.query)
		}
		if strings.Contains(last.query, "Create issues in editor") {
			t.Fatalf("user title must never be interpolated into GraphQL query")
		}
		inputBytes, _ := json.Marshal(last.variables["input"])
		var input map[string]any
		_ = json.Unmarshal(inputBytes, &input)
		if input["teamId"] != "team-1" || input["projectId"] != "proj-1" || input["priority"] != float64(2) || input["assigneeId"] != "usr-1" {
			t.Fatalf("unexpected GraphQL input variables: %s", inputBytes)
		}
	})

	t.Run("validation errors and GraphQL failure", func(t *testing.T) {
		p, _ := newLinearForTest(t, "k", func(query string, _ map[string]any) (int, string) {
			if strings.Contains(query, "DispatchTeamCreateMeta") {
				return http.StatusOK, `{"data":{"teams":{"nodes":[{"id":"team-1","key":"ENG","name":"Engineering","labels":{"nodes":[{"id":"lbl-1","name":"Bug"}]}}]},"issueLabels":{"nodes":[]}}}`
			}
			return http.StatusOK, `{"data":{"issueCreate":null},"errors":[{"message":"Team archived"}]}`
		})
		guarded := guard(p)

		if _, err := CreateProjectIssue(ctx, guarded, linearProject, CreateIssueRequest{Title: "Bad prio", Priority: "super-urgent"}); err == nil || !strings.Contains(err.Error(), "invalid Linear priority") {
			t.Fatalf("expected invalid priority error, got %v", err)
		}
		if _, err := CreateProjectIssue(ctx, guarded, linearProject, CreateIssueRequest{Title: "Bad label", Labels: []string{"nonexistent"}}); err == nil || !strings.Contains(err.Error(), "unknown Linear label") {
			t.Fatalf("expected unknown label error, got %v", err)
		}
		if _, err := CreateProjectIssue(ctx, guarded, linearProject, CreateIssueRequest{Title: "API fail"}); err == nil || !strings.Contains(err.Error(), "Team archived") {
			t.Fatalf("expected GraphQL error surfaced, got %v", err)
		}
	})
}

func TestExternalConnectorCreateSchemaAndCreate(t *testing.T) {
	ctx := context.Background()

	t.Run("create_schema and create through guard", func(t *testing.T) {
		ext, capture := newFixture(t, "tracker", config.ConnectorConfig{})
		p, _ := NewRegistry(ext).Get("tracker")
		if !ProviderSupportsCreate(ctx, p) {
			t.Fatal("expected tracker fixture to support create")
		}
		schema, err := ProviderCreateSchema(ctx, p, trackerProject)
		if err != nil {
			t.Fatalf("ProviderCreateSchema: %v", err)
		}
		if schema.SchemaVersion != 1 || schema.Source != "tracker" || schema.DisplayName != "Tracker" {
			t.Fatalf("unexpected external schema: %+v", schema)
		}
		if len(schema.Fields) != 3 || schema.Fields[0].Key != "severity" || schema.Fields[0].Label != "Severity !" {
			t.Fatalf("expected sanitized fields with invalid key dropped, got %+v", schema.Fields)
		}

		detail, err := CreateProjectIssue(ctx, p, trackerProject, CreateIssueRequest{
			Title:  "Fix outage",
			Body:   "Details here",
			Labels: []string{"bug"},
			Fields: map[string]string{"severity": "critical", "component": "api"},
		})
		if err != nil {
			t.Fatalf("CreateProjectIssue: %v", err)
		}
		if detail.ID != "T-42" || detail.Title != "Created Issue" || detail.Source != "tracker" || detail.Project != "app" || detail.Body != "Line 1\nLine 2" {
			t.Fatalf("expected sanitized created issue with forced source/project, got %+v", detail)
		}
		if strings.Join(detail.Labels, ",") != "bug,hidden" {
			t.Fatalf("unexpected labels: %v", detail.Labels)
		}
		req := readCapture(t, capture, "create.json")
		for _, want := range []string{`"operation":"create"`, `"title":"Fix outage"`, `"severity":"critical"`, `"component":"api"`} {
			if !strings.Contains(req, want) {
				t.Errorf("create request missing %s: %s", want, req)
			}
		}
		if args := readCapture(t, capture, "create.args"); args != "create\n" {
			t.Fatalf("create args must not include issue fields: got %q", args)
		}
	})

	t.Run("readonly connector returns ErrUnsupported", func(t *testing.T) {
		ext, _ := newFixture(t, "tracker", config.ConnectorConfig{Env: map[string]string{"MODE": "readonly"}})
		p, _ := NewRegistry(ext).Get("tracker")
		if ProviderSupportsCreate(ctx, p) {
			t.Fatal("expected readonly connector not to support create")
		}
		if _, err := ProviderCreateSchema(ctx, p, trackerProject); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("expected ErrUnsupported, got %v", err)
		}
		if _, err := CreateProjectIssue(ctx, p, trackerProject, CreateIssueRequest{Title: "Hi"}); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("expected ErrUnsupported, got %v", err)
		}
	})

	t.Run("bad schema version and invalid created ID are rejected", func(t *testing.T) {
		badSchema, _ := newFixture(t, "tracker", config.ConnectorConfig{Env: map[string]string{"MODE": "bad_schema"}})
		p1, _ := NewRegistry(badSchema).Get("tracker")
		if _, err := ProviderCreateSchema(ctx, p1, trackerProject); err == nil || !strings.Contains(err.Error(), "version 99") {
			t.Fatalf("expected unsupported schema version error, got %v", err)
		}

		badCreate, _ := newFixture(t, "tracker", config.ConnectorConfig{Env: map[string]string{"MODE": "bad_create"}})
		p2, _ := NewRegistry(badCreate).Get("tracker")
		if _, err := CreateProjectIssue(ctx, p2, trackerProject, CreateIssueRequest{Title: "Hi"}); err == nil || !strings.Contains(err.Error(), "invalid issue ID") {
			t.Fatalf("expected invalid issue ID rejection, got %v", err)
		}
	})
}
