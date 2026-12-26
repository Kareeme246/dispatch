package issues

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

type memIssueStore struct {
	issues map[string]model.InternalIssue
}

func (m *memIssueStore) CreateIssue(project string, draft model.IssueDraft, author string) (model.InternalIssue, error) {
	it := model.InternalIssue{Project: project, ID: fmt.Sprintf("D-%d", len(m.issues)+1), Title: draft.Title, Body: draft.Body, State: model.IssueStateOpen, Author: author}
	m.issues[project+"/"+it.ID] = it
	return it, nil
}

func (m *memIssueStore) GetIssue(project, id string) (model.InternalIssue, error) {
	it, ok := m.issues[project+"/"+strings.ToUpper(id)]
	if !ok {
		return model.InternalIssue{}, errors.New("not found")
	}
	return it, nil
}

func (m *memIssueStore) ListIssues(project, state string) ([]model.InternalIssue, error) {
	var out []model.InternalIssue
	for _, it := range m.issues {
		if it.Project == project && (state == "all" || it.State == state) {
			out = append(out, it)
		}
	}
	return out, nil
}

func newMemIssueStore(items ...model.InternalIssue) *memIssueStore {
	m := &memIssueStore{issues: map[string]model.InternalIssue{}}
	for _, it := range items {
		m.issues[it.Project+"/"+it.ID] = it
	}
	return m
}

func TestDispatchProviderServesStoredIssues(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	st := newMemIssueStore(
		model.InternalIssue{Project: "app", ID: "D-1", Title: "Bump lipgloss", Body: "Fix widths", State: model.IssueStateOpen, Author: "kareem", CreatedAt: now.Add(-3 * time.Hour)},
		model.InternalIssue{Project: "app", ID: "D-2", Title: "Done already", State: model.IssueStateClosed},
	)
	p := NewDispatchProvider(st)
	p.now = func() time.Time { return now }
	reg := NewRegistry(p)
	prov, _ := reg.Get("dispatch")
	project := model.Project{Name: "app"}

	if !prov.Available() || !prov.Enabled(project) || !prov.MatchesID("d-7") || prov.MatchesID("ENG-7") || prov.MatchesID("42") {
		t.Fatalf("unexpected availability or ID matching")
	}
	list, err := prov.List(context.Background(), project, "open", 50)
	if err != nil || len(list) != 1 {
		t.Fatalf("expected one open issue, got %+v err=%v", list, err)
	}
	if got := list[0]; got.Source != "dispatch" || got.ID != "D-1" || got.Created != "3h ago" || got.Author != "kareem" || got.URL != "" {
		t.Fatalf("unexpected listed issue %+v", got)
	}
	detail, err := prov.Get(context.Background(), project, "D-1")
	if err != nil || detail.Body != "Fix widths" || detail.Title != "Bump lipgloss" {
		t.Fatalf("unexpected detail %+v err=%v", detail, err)
	}
	if _, err := prov.Get(context.Background(), project, "D-9"); err == nil {
		t.Fatalf("expected a missing issue to error")
	}
	if closed, err := prov.IssueClosed(context.Background(), project, "D-2"); err != nil || !closed {
		t.Fatalf("expected D-2 reported closed, got %v err=%v", closed, err)
	}
	if _, err := prov.ValidateScope(context.Background(), "x"); err == nil {
		t.Fatalf("expected dispatch to refuse a scope")
	}
}

func TestDispatchProviderCreatesIssues(t *testing.T) {
	p := NewDispatchProvider(newMemIssueStore())
	project := model.Project{Name: "app"}
	ctx := context.Background()

	schema, err := ProviderCreateSchema(ctx, p, project)
	if err != nil || schema.Source != "dispatch" || len(schema.Fields) != 0 {
		t.Fatalf("expected an empty dispatch schema, got %+v err=%v", schema, err)
	}
	detail, err := CreateProjectIssue(ctx, p, project, CreateIssueRequest{Title: " Bump lipgloss ", Body: "Fix widths\n"})
	if err != nil || detail.ID != "D-1" || detail.Source != "dispatch" || detail.Title != "Bump lipgloss" || detail.Body != "Fix widths" {
		t.Fatalf("unexpected created issue %+v err=%v", detail, err)
	}
	bad := map[string]CreateIssueRequest{
		"labels":     {Title: "x", Labels: []string{"bug"}},
		"long title": {Title: strings.Repeat("t", 201)},
		"long body":  {Title: "x", Body: strings.Repeat("b", 65<<10)},
	}
	for name, req := range bad {
		if _, err := CreateProjectIssue(ctx, p, project, req); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
}

func TestDispatchProviderWithoutStoreIsUnavailable(t *testing.T) {
	var nilStore *memIssueStore
	p := NewDispatchProvider(nilStore)
	if p.Available() || p.StatusNote() == "" {
		t.Fatalf("expected a typed-nil store to leave the provider unavailable")
	}
	if _, err := p.List(context.Background(), model.Project{Name: "app"}, "open", 10); err == nil {
		t.Fatalf("expected List to fail without a store")
	}
}

func TestResolvePrefersDispatchForAnExistingDispatchIssue(t *testing.T) {
	cfg := config.DefaultConfig("")
	cfg.Linear.APIKey = "lin_api_test"
	st := newMemIssueStore(model.InternalIssue{Project: "app", ID: "D-3", Title: "x", State: model.IssueStateOpen})
	reg := NewDefaultRegistry(&fakeRunner{}, cfg, st)
	project := model.Project{Name: "app", Sources: map[string]string{"linear": "ENG"}}

	p, err := reg.Resolve(project, "", "D-3")
	if err != nil || p.Name() != "dispatch" {
		t.Fatalf("expected D-3 resolved to dispatch, got %v err=%v", p, err)
	}
	if _, err := reg.Resolve(project, "", "D-4"); !errors.Is(err, ErrAmbiguousID) {
		t.Fatalf("expected an unknown D-4 to stay ambiguous with linear, got %v", err)
	}
	if p, err := reg.Resolve(project, "", "ENG-4"); err != nil || p.Name() != "linear" {
		t.Fatalf("expected ENG-4 resolved to linear, got %v err=%v", p, err)
	}
}

func TestConnectorsHideTheDispatchSource(t *testing.T) {
	reg := NewDefaultRegistry(&fakeRunner{}, config.DefaultConfig(""), newMemIssueStore())
	for _, p := range reg.Connectors() {
		if p.Name() == "dispatch" {
			t.Fatalf("expected dispatch hidden from configurable connectors")
		}
	}
	if !IsBuiltin("dispatch") || !IsInternal("Dispatch") {
		t.Fatalf("expected dispatch to be a reserved built-in name")
	}
}
