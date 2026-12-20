package issues

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestLinearProjectScopingAndListScopes(t *testing.T) {
	p, fake := newLinearForTest(t, "lin_api_secret", func(query string, vars map[string]any) (int, string) {
		switch {
		case strings.Contains(query, "DispatchWorkspaceScopes"):
			return http.StatusOK, `{"data":{
				"teams":{"nodes":[
					{"key":"DES","name":"Design"},
					{"key":"ENG","name":"Engineering"}
				]},
				"projects":{"nodes":[
					{"id":"p1","name":"Dispatch","slugId":"dispatch-1","state":"started","teams":{"nodes":[{"key":"ENG","name":"Engineering"}]}},
					{"id":"p2","name":"Shared","slugId":"shared-2","state":"planned","teams":{"nodes":[{"key":"ENG","name":"Engineering"},{"key":"DES","name":"Design"}]}},
					{"id":"p3","name":"Dropped","slugId":"dropped-3","state":"canceled","teams":{"nodes":[{"key":"ENG","name":"Engineering"}]}}
				]}
			}}`
		case strings.Contains(query, "DispatchTeam"):
			if key, _ := vars["key"].(string); strings.EqualFold(key, "ENG") {
				return http.StatusOK, `{"data":{"teams":{"nodes":[{"key":"ENG","name":"Engineering"}]}}}`
			}
			return http.StatusOK, `{"data":{"teams":{"nodes":[]}}}`
		case strings.Contains(query, "DispatchProjects"):
			return http.StatusOK, `{"data":{"projects":{"nodes":[
				{"id":"p1","name":"Dispatch","slugId":"dispatch-1","state":"started","teams":{"nodes":[{"key":"ENG","name":"Engineering"}]}},
				{"id":"p2","name":"Shared","slugId":"shared-2","state":"planned","teams":{"nodes":[{"key":"ENG","name":"Engineering"},{"key":"DES","name":"Design"}]}}
			]}}}`
		default:
			return http.StatusOK, linearListResponse
		}
	})

	ctx := context.Background()

	projTeamAndProject := model.Project{Name: "dispatch", Sources: map[string]string{"linear": "ENG/Dispatch"}}
	if !p.Enabled(projTeamAndProject) {
		t.Fatal("expected ENG/Dispatch to enable Linear")
	}
	if _, err := p.List(ctx, projTeamAndProject, "open", 20); err != nil {
		t.Fatalf("list ENG/Dispatch: %v", err)
	}
	filterJSON, _ := json.Marshal(fake.calls[len(fake.calls)-1].variables["filter"])
	if !strings.Contains(string(filterJSON), `"team":{"key":{"eqIgnoreCase":"ENG"}}`) ||
		!strings.Contains(string(filterJSON), `"project":{"name":{"eqIgnoreCase":"Dispatch"}}`) {
		t.Fatalf("expected both team and project filters, got %s", filterJSON)
	}

	projOnly := model.Project{Name: "dispatch", Sources: map[string]string{"linear": "project:Shared"}}
	if !p.Enabled(projOnly) {
		t.Fatal("expected project:Shared to enable Linear")
	}
	if _, err := p.List(ctx, projOnly, "open", 20); err != nil {
		t.Fatalf("list project:Shared: %v", err)
	}
	filterJSON, _ = json.Marshal(fake.calls[len(fake.calls)-1].variables["filter"])
	if strings.Contains(string(filterJSON), `"team"`) ||
		!strings.Contains(string(filterJSON), `"project":{"name":{"eqIgnoreCase":"Shared"}}`) {
		t.Fatalf("expected project-only filter without team, got %s", filterJSON)
	}

	got, err := p.ValidateScope(ctx, "eng/dispatch")
	if err != nil || got != "ENG/Dispatch" {
		t.Fatalf("ValidateScope(eng/dispatch) = %q, %v; want ENG/Dispatch", got, err)
	}
	got, err = p.ValidateScope(ctx, "project:shared-2")
	if err != nil || got != "project:Shared" {
		t.Fatalf("ValidateScope(project:shared-2) = %q, %v; want project:Shared", got, err)
	}
	got, err = p.ValidateScope(ctx, "dispatch")
	if err != nil || got != "ENG/Dispatch" {
		t.Fatalf("ValidateScope(dispatch) = %q, %v; want ENG/Dispatch", got, err)
	}

	scopes, err := ListProviderScopes(ctx, guard(p))
	if err != nil {
		t.Fatalf("ListProviderScopes: %v", err)
	}
	if len(scopes) != 4 {
		t.Fatalf("expected 2 non-canceled projects + 2 teams, got %+v", scopes)
	}
	if scopes[0].Scope != "ENG/Dispatch" || scopes[0].Kind != "project" {
		t.Fatalf("unexpected first scope: %+v", scopes[0])
	}
	if scopes[1].Scope != "project:Shared" || scopes[1].Kind != "project" {
		t.Fatalf("unexpected second scope: %+v", scopes[1])
	}
	if scopes[2].Scope != "DES" || scopes[3].Scope != "ENG" {
		t.Fatalf("expected sorted teams after projects, got %+v", scopes[2:])
	}
}

func TestGitHubSourceScopeOverrideAndDisable(t *testing.T) {
	runner := &fakeRunner{
		lookPath: map[string]string{"gh-axi": "/usr/local/bin/gh-axi"},
		stdout:   []byte("issues[0]\n"),
	}
	gh := NewGitHubProvider(runner)
	ctx := context.Background()

	if canonical, err := gh.ValidateScope(ctx, "acme/tracker"); err != nil || canonical != "acme/tracker" {
		t.Fatalf("ValidateScope(acme/tracker) = %q, %v", canonical, err)
	}
	if canonical, err := gh.ValidateScope(ctx, "OFF"); err != nil || canonical != "off" {
		t.Fatalf("ValidateScope(OFF) = %q, %v", canonical, err)
	}
	if _, err := gh.ValidateScope(ctx, "invalid"); err == nil {
		t.Fatal("expected invalid GitHub slug to be rejected")
	}

	overridden := model.Project{
		Name:    "app",
		Owner:   "orig",
		Repo:    "app",
		Sources: map[string]string{"github": "acme/tracker"},
	}
	if !gh.Enabled(overridden) {
		t.Fatal("expected overridden GitHub project to be enabled")
	}
	if _, err := gh.List(ctx, overridden, "open", 10); err != nil {
		t.Fatalf("List overridden: %v", err)
	}
	if len(runner.calls) == 0 || !strings.Contains(strings.Join(runner.calls[0].args, " "), "-R acme/tracker") {
		t.Fatalf("expected gh-axi to target acme/tracker, got calls %+v", runner.calls)
	}

	disabled := model.Project{
		Name:    "app",
		Owner:   "orig",
		Repo:    "app",
		Sources: map[string]string{"github": "off"},
	}
	if gh.Enabled(disabled) {
		t.Fatal("expected github=off to disable GitHubProvider")
	}
}
