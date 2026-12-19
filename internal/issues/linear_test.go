package issues

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

type linearCall struct {
	auth      string
	query     string
	variables map[string]any
}

type fakeLinear struct {
	mu      sync.Mutex
	calls   []linearCall
	respond func(query string, vars map[string]any) (int, string)
}

func (f *fakeLinear) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	_ = json.Unmarshal(body, &req)
	f.mu.Lock()
	f.calls = append(f.calls, linearCall{auth: r.Header.Get("Authorization"), query: req.Query, variables: req.Variables})
	f.mu.Unlock()
	status, out := f.respond(req.Query, req.Variables)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, out)
}

func newLinearForTest(t *testing.T, key string, respond func(string, map[string]any) (int, string)) (*LinearProvider, *fakeLinear) {
	t.Helper()
	t.Setenv(config.LinearAPIKeyEnv, "")
	fake := &fakeLinear{respond: respond}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	cfg := config.DefaultConfig(t.TempDir())
	cfg.Linear = config.LinearConfig{APIKey: key, APIURL: srv.URL}
	p := NewLinearProvider(cfg)
	p.now = func() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC) }
	return p, fake
}

var linearProject = model.Project{Name: "app", Sources: map[string]string{"linear": "ENG"}}

const linearListResponse = `{"data":{"issues":{"nodes":[
  {"identifier":"ENG-12","title":"Fix login","url":"https://linear.app/acme/issue/ENG-12","createdAt":"2026-12-19T09:00:00Z",
   "state":{"name":"In Progress","type":"started"},"creator":{"name":"Ana Lima","displayName":"ana"},"labels":{"nodes":[{"name":"bug"}]}},
  {"identifier":"ENG-9","title":"Old","url":"https://linear.app/acme/issue/ENG-9","createdAt":"2026-11-01T12:00:00Z",
   "state":{"name":"Todo","type":"unstarted"},"creator":null,"labels":{"nodes":[]}}
]}}}`

func TestLinearListFiltersByTeamAndState(t *testing.T) {
	p, fake := newLinearForTest(t, "lin_api_secret", func(string, map[string]any) (int, string) {
		return http.StatusOK, linearListResponse
	})
	if !p.Available() || !p.Enabled(linearProject) || p.Enabled(model.Project{Name: "gh-only"}) {
		t.Fatal("expected linear to be available and enabled only for projects with a team")
	}
	items, err := p.List(context.Background(), linearProject, "open", 20)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 issues, got %+v", items)
	}
	got := items[0]
	if got.ID != "ENG-12" || got.Source != "linear" || got.State != "In Progress" || got.Author != "ana" || got.Created != "3h ago" || got.Labels[0] != "bug" || got.URL != "https://linear.app/acme/issue/ENG-12" {
		t.Fatalf("unexpected mapping: %+v", got)
	}
	if items[1].Author != "" || items[1].Created != "1mo ago" {
		t.Fatalf("unexpected second issue: %+v", items[1])
	}

	call := fake.calls[0]
	if call.auth != "lin_api_secret" {
		t.Fatalf("personal API keys go in the Authorization header as-is, got %q", call.auth)
	}
	filter, _ := json.Marshal(call.variables["filter"])
	want := `{"state":{"type":{"nin":["completed","canceled","duplicate"]}},"team":{"key":{"eqIgnoreCase":"ENG"}}}`
	if string(filter) != want || call.variables["first"] != float64(20) {
		t.Fatalf("unexpected variables: filter=%s first=%v", filter, call.variables["first"])
	}

	for state, frag := range map[string]string{"closed": `"in":["completed"`, "all": `{"team"`} {
		if _, err := p.List(context.Background(), linearProject, state, 500); err != nil {
			t.Fatalf("list %s: %v", state, err)
		}
		last := fake.calls[len(fake.calls)-1]
		f, _ := json.Marshal(last.variables["filter"])
		if !strings.Contains(string(f), frag) || last.variables["first"] != float64(linearMaxPage) {
			t.Fatalf("state %s: unexpected filter %s first=%v", state, f, last.variables["first"])
		}
	}
	if _, err := p.List(context.Background(), linearProject, "weird", 5); err == nil {
		t.Fatal("expected an invalid state to be rejected")
	}
	if _, err := p.List(context.Background(), model.Project{Name: "none"}, "open", 5); err == nil {
		t.Fatal("expected a project without a team to be rejected")
	}
}

func TestLinearQueriesNeverInterpolateInput(t *testing.T) {
	p, fake := newLinearForTest(t, "k", func(string, map[string]any) (int, string) {
		return http.StatusOK, `{"data":{"issues":{"nodes":[]}}}`
	})
	evil := `ENG"}}) { viewer { id } } #`
	if _, err := p.List(context.Background(), model.Project{Name: "app", Sources: map[string]string{"linear": evil}}, "open", 5); err != nil {
		t.Fatalf("list: %v", err)
	}
	call := fake.calls[0]
	if strings.Contains(call.query, evil) || strings.Contains(call.query, "viewer") {
		t.Fatalf("user input leaked into the GraphQL document: %s", call.query)
	}
	filter, _ := call.variables["filter"].(map[string]any)
	team, _ := filter["team"].(map[string]any)
	key, _ := team["key"].(map[string]any)
	if key["eqIgnoreCase"] != evil {
		t.Fatalf("expected the scope to travel verbatim in variables.filter.team.key.eqIgnoreCase, got %v", call.variables)
	}
}

func TestLinearGetSortsCommentsAndMapsErrors(t *testing.T) {
	p, fake := newLinearForTest(t, "lin_api_personal", func(_ string, vars map[string]any) (int, string) {
		if vars["id"] == "ENG-404" {
			return http.StatusOK, `{"data":{"issue":null},"errors":[{"message":"Entity not found: Issue","extensions":{"code":"INVALID_INPUT"}}]}`
		}
		return http.StatusOK, `{"data":{"issue":{"identifier":"ENG-12","title":"Fix login","url":"https://linear.app/acme/issue/ENG-12",
		  "createdAt":"2026-12-18T12:00:00Z","description":"Login fails","state":{"name":"Todo","type":"unstarted"},
		  "creator":{"name":"Ana","displayName":"ana"},"labels":{"nodes":[]},
		  "comments":{"nodes":[{"body":"second","createdAt":"2026-12-19T10:00:00Z","user":{"name":"Bo","displayName":""}},
		                       {"body":"first","createdAt":"2026-12-18T13:00:00Z","user":null}]}}}}`
	})
	detail, err := p.Get(context.Background(), linearProject, "eng-12")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if detail.Body != "Login fails" || len(detail.Comments) != 2 || detail.Comments[0].Body != "first" || detail.Comments[1].Author != "Bo" {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	if fake.calls[0].variables["id"] != "ENG-12" || fake.calls[0].auth != "lin_api_personal" {
		t.Fatalf("expected an upper-cased identifier and the personal API key sent as-is, got %+v", fake.calls[0])
	}
	if _, err := p.Get(context.Background(), linearProject, "ENG-404"); err == nil || err.Error() != "linear issue ENG-404 not found" {
		t.Fatalf("expected a not-found error, got %v", err)
	}
	calls := len(fake.calls)
	if _, err := p.Get(context.Background(), linearProject, "42"); err == nil {
		t.Fatal("expected a non-Linear ID to be rejected")
	}
	if len(fake.calls) != calls {
		t.Fatal("expected no request for an invalid ID")
	}
}

func TestLinearIssueClosedAndTeamLookup(t *testing.T) {
	p, _ := newLinearForTest(t, "k", func(query string, vars map[string]any) (int, string) {
		switch {
		case strings.Contains(query, "DispatchTeam") && vars["key"] == "eng":
			return http.StatusOK, `{"data":{"teams":{"nodes":[{"key":"ENG","name":"Engineering"}]}}}`
		case strings.Contains(query, "DispatchTeam"):
			return http.StatusOK, `{"data":{"teams":{"nodes":[]}}}`
		case vars["id"] == "ENG-1":
			return http.StatusOK, `{"data":{"issue":{"state":{"type":"completed"}}}}`
		default:
			return http.StatusOK, `{"data":{"issue":{"state":{"type":"started"}}}}`
		}
	})
	ctx := context.Background()
	if closed, err := p.IssueClosed(ctx, linearProject, "ENG-1"); err != nil || !closed {
		t.Fatalf("expected a completed issue to be closed, got %v %v", closed, err)
	}
	if closed, err := p.IssueClosed(ctx, linearProject, "ENG-2"); err != nil || closed {
		t.Fatalf("expected a started issue to be open, got %v %v", closed, err)
	}
	if key, err := p.ValidateScope(ctx, "eng"); err != nil || key != "ENG" {
		t.Fatalf("expected the team key to be canonicalized, got %q %v", key, err)
	}
	if _, err := p.ValidateScope(ctx, "NOPE"); err == nil {
		t.Fatal("expected an unknown team to be rejected")
	}
}

func TestLinearAuthAndTransportSafety(t *testing.T) {
	p, _ := newLinearForTest(t, "bad", func(string, map[string]any) (int, string) {
		return http.StatusBadRequest, `{"errors":[{"message":"Authentication required, not authenticated","extensions":{"code":"AUTHENTICATION_ERROR"}}]}`
	})
	_, err := p.List(context.Background(), linearProject, "open", 5)
	if err == nil || !strings.Contains(err.Error(), "API key was rejected") || strings.Contains(err.Error(), "bad") {
		t.Fatalf("expected a key-rejected error that does not echo the key, got %v", err)
	}

	t.Setenv(config.LinearAPIKeyEnv, "")
	none := NewLinearProvider(config.DefaultConfig(t.TempDir()))
	if none.Available() {
		t.Fatal("expected linear to be unavailable without a key")
	}
	if _, err := none.List(context.Background(), linearProject, "open", 5); !errors.Is(err, ErrLinearNoKey) {
		t.Fatalf("expected ErrLinearNoKey, got %v", err)
	}

	cfg := config.DefaultConfig(t.TempDir())
	cfg.Linear = config.LinearConfig{APIKey: "from-file", APIURL: "http://linear.example.com/graphql"}
	t.Setenv(config.LinearAPIKeyEnv, "from-env")
	plain := NewLinearProvider(cfg)
	if plain.apiKey != "from-env" {
		t.Fatalf("expected the environment key to win, got %q", plain.apiKey)
	}
	if _, err := plain.List(context.Background(), linearProject, "open", 5); err == nil || !strings.Contains(err.Error(), "must use https") {
		t.Fatalf("expected a plain-http endpoint to be refused, got %v", err)
	}

	target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("redirect was followed with Authorization %q", r.Header.Get("Authorization"))
	}))
	defer target.Close()
	redirecting, _ := newLinearForTest(t, "k", func(string, map[string]any) (int, string) { return http.StatusOK, "{}" })
	redirector := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer redirector.Close()
	redirecting.endpoint = redirector.URL
	if _, err := redirecting.List(context.Background(), linearProject, "open", 5); err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("expected the redirect to be refused, got %v", err)
	}
}
