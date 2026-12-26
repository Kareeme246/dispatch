package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

type fakeCreatableProvider struct {
	mu          sync.Mutex
	name        string
	displayName string
	available   bool
	enabledFn   func(model.Project) bool
	items       []model.Issue
	schema      issues.CreateSchema
	schemaErr   error
	createFn    func(project model.Project, req issues.CreateIssueRequest) (*model.IssueDetail, error)
	createdReqs []issues.CreateIssueRequest
}

func (p *fakeCreatableProvider) Name() string        { return p.name }
func (p *fakeCreatableProvider) DisplayName() string { return p.displayName }
func (p *fakeCreatableProvider) Available() bool     { return p.available }
func (p *fakeCreatableProvider) StatusNote() string  { return "ready" }
func (p *fakeCreatableProvider) Enabled(proj model.Project) bool {
	if p.enabledFn != nil {
		return p.enabledFn(proj)
	}
	return true
}
func (p *fakeCreatableProvider) MatchesID(string) bool { return false }
func (p *fakeCreatableProvider) List(context.Context, model.Project, string, int) ([]model.Issue, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]model.Issue(nil), p.items...), nil
}
func (p *fakeCreatableProvider) Get(context.Context, model.Project, string) (*model.IssueDetail, error) {
	return nil, issues.ErrUnsupported
}
func (p *fakeCreatableProvider) IssueClosed(context.Context, model.Project, string) (bool, error) {
	return false, issues.ErrUnsupported
}
func (p *fakeCreatableProvider) ValidateScope(_ context.Context, s string) (string, error) {
	return s, nil
}
func (p *fakeCreatableProvider) CreateSchema(context.Context, model.Project) (issues.CreateSchema, error) {
	if p.schemaErr != nil {
		return issues.CreateSchema{}, p.schemaErr
	}
	return p.schema, nil
}
func (p *fakeCreatableProvider) Create(_ context.Context, project model.Project, req issues.CreateIssueRequest) (*model.IssueDetail, error) {
	p.mu.Lock()
	p.createdReqs = append(p.createdReqs, req)
	fn := p.createFn
	p.mu.Unlock()
	if fn != nil {
		return fn(project, req)
	}
	return &model.IssueDetail{
		Issue: model.Issue{
			Source:  p.name,
			ID:      "NEW-1",
			Title:   req.Title,
			State:   "open",
			Labels:  req.Labels,
			Project: project.Name,
		},
		Body: req.Body,
	}, nil
}

func newEditorTestModel(t *testing.T, providers ...issues.Provider) *Model {
	t.Helper()
	m, _, _, _ := newTestHarnessModel(t)
	reg := issues.NewRegistry(providers...)
	m.issueReg = reg
	m.issueProviders = reg.All()
	m.width = 130
	m.height = 38
	m.activePane = paneMain
	m.mainTab = tabIssues
	return m
}

func TestIssueEditorOpenSwitchSourcesAndCreate(t *testing.T) {
	gh := &fakeCreatableProvider{
		name:        model.SourceGitHub,
		displayName: "GitHub",
		available:   true,
		schema:      issues.DefaultGitHubCreateSchema(),
		createFn: func(proj model.Project, req issues.CreateIssueRequest) (*model.IssueDetail, error) {
			return &model.IssueDetail{
				Issue: model.Issue{
					Source:  model.SourceGitHub,
					ID:      "91",
					Title:   req.Title,
					State:   "open",
					Labels:  req.Labels,
					URL:     "https://github.com/acme/alpha/issues/91",
					Project: proj.Name,
				},
				Body: req.Body,
			}, nil
		},
	}
	lin := &fakeCreatableProvider{
		name:        model.SourceLinear,
		displayName: "Linear",
		available:   true,
		schema: issues.CreateSchema{
			SchemaVersion: issues.CreateSchemaVersion,
			Source:        model.SourceLinear,
			DisplayName:   "Linear",
			Fields: []issues.CreateFieldSpec{
				{
					Key:     "priority",
					Label:   "Priority",
					Type:    issues.FieldTypeSelect,
					Default: "none",
					Options: []issues.CreateFieldOption{
						{Value: "none", Label: "No priority"},
						{Value: "urgent", Label: "Urgent"},
						{Value: "high", Label: "High"},
					},
				},
				{
					Key:         "labels",
					Label:       "Labels",
					Type:        issues.FieldTypeLabels,
					Placeholder: "bug, feature",
					Options: []issues.CreateFieldOption{
						{Value: "Feature", Label: "Feature"},
						{Value: "Bug", Label: "Bug"},
					},
				},
			},
		},
		createFn: func(proj model.Project, req issues.CreateIssueRequest) (*model.IssueDetail, error) {
			return &model.IssueDetail{
				Issue: model.Issue{
					Source:  model.SourceLinear,
					ID:      "OFF-25",
					Title:   req.Title,
					State:   "Todo",
					Labels:  req.Labels,
					URL:     "https://linear.app/acme/issue/OFF-25",
					Project: proj.Name,
				},
				Body: req.Body,
			}, nil
		},
	}

	m := newEditorTestModel(t, gh, lin)

	footer := viewText(m)
	if !strings.Contains(footer, "Shift+N new issue") {
		t.Fatalf("expected Issues tab footer to advertise Shift+N new issue:\n%s", footer)
	}

	cmd := sendKey(m, "N")
	if m.issueEditor == nil {
		t.Fatalf("expected Shift+N to open issue editor modal")
	}
	pumpCmd(m, cmd)

	plain := viewText(m)
	for _, want := range []string{"new issue · alpha", "GitHub", "Linear", "Title *", "Description"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("expected %q in issue editor view:\n%s", want, plain)
		}
	}
	for _, forbidden := range []string{"╔", "╚", "║"} {
		if strings.Contains(plain, forbidden) {
			t.Fatalf("expected no legacy DoubleBorder %q in issue editor", forbidden)
		}
	}

	m.Update(tea.PasteMsg{Content: "Add issue editor"})
	sendKey(m, "tab")
	m.Update(tea.PasteMsg{Content: "Line one\nLine two"})

	sendKey(m, "ctrl+right")
	if m.issueEditor.activeSourceName() != model.SourceLinear {
		t.Fatalf("expected ctrl+right to switch to linear, got %q", m.issueEditor.activeSourceName())
	}
	if m.issueEditor.titleInput.Value() != "Add issue editor" || m.issueEditor.bodyInput.Value() != "Line one\nLine two" {
		t.Fatalf("expected title and body draft preserved across source switch")
	}
	linView := viewText(m)
	if !strings.Contains(linView, "Priority") || !strings.Contains(linView, "available: Feature, Bug") {
		t.Fatalf("expected Linear dynamic schema fields and label hints:\n%s", linView)
	}

	sendKey(m, "tab")
	sendKey(m, "l")
	sendKey(m, "l")
	sendKey(m, "tab")
	m.Update(tea.PasteMsg{Content: "Feature"})

	sendKey(m, "ctrl+left")
	if m.issueEditor.activeSourceName() != model.SourceGitHub {
		t.Fatalf("expected ctrl+left to switch back to github")
	}
	sendKey(m, "shift+tab")
	sendKey(m, "shift+tab")
	sendKey(m, "shift+tab")
	sendKey(m, "shift+tab")
	for m.issueEditor.currentTarget().kind != editorFocusSource {
		sendKey(m, "shift+tab")
	}
	sendKey(m, "e")
	if m.issueEditor.activeSourceName() != model.SourceLinear {
		t.Fatalf("expected e on source bar to switch back to linear, got %q", m.issueEditor.activeSourceName())
	}

	submitCmd := sendKey(m, "ctrl+s")
	if !m.issueEditor.submitting {
		t.Fatalf("expected submitting state while creating issue")
	}
	pumpCmd(m, submitCmd)

	if m.issueEditor != nil {
		t.Fatalf("expected modal closed after successful creation")
	}
	if m.toastText != "Created OFF-25" || m.toastErr {
		t.Fatalf("expected Created OFF-25 toast, got %q (err=%v)", m.toastText, m.toastErr)
	}
	if len(m.issues) == 0 || m.issues[m.issueCursor].ID != "OFF-25" {
		t.Fatalf("expected newly created issue selected in issues list, got cursor=%d items=%+v", m.issueCursor, m.issues)
	}
	if len(lin.createdReqs) != 1 {
		t.Fatalf("expected 1 create request to Linear, got %d", len(lin.createdReqs))
	}
	gotReq := lin.createdReqs[0]
	if gotReq.Title != "Add issue editor" || gotReq.Body != "Line one\nLine two" || gotReq.Priority != "high" || strings.Join(gotReq.Labels, ",") != "Feature" {
		t.Fatalf("unexpected create request: %+v", gotReq)
	}
}

func TestIssueEditorValidationErrorPreservesDraftAndCreateDispatch(t *testing.T) {
	failNext := true
	tracker := &fakeCreatableProvider{
		name:        "tracker",
		displayName: "Tracker",
		available:   true,
		schema: issues.CreateSchema{
			SchemaVersion: issues.CreateSchemaVersion,
			Source:        "tracker",
			DisplayName:   "Tracker",
			Fields: []issues.CreateFieldSpec{
				{Key: "component", Label: "Component", Type: issues.FieldTypeText, Required: true},
			},
		},
		createFn: func(proj model.Project, req issues.CreateIssueRequest) (*model.IssueDetail, error) {
			if failNext {
				failNext = false
				return nil, errors.New("tracker API 503")
			}
			return &model.IssueDetail{
				Issue: model.Issue{
					Source:  "tracker",
					ID:      "T-88",
					Title:   req.Title,
					State:   "open",
					Project: proj.Name,
				},
				Body: req.Body,
			}, nil
		},
	}

	m := newEditorTestModel(t, tracker)
	cmd := sendKey(m, "N")
	pumpCmd(m, cmd)

	sendKey(m, "ctrl+s")
	if m.issueEditor == nil || !strings.Contains(m.issueEditor.errText, "title is required") {
		t.Fatalf("expected inline title validation error, got %q", m.issueEditor.errText)
	}

	m.Update(tea.PasteMsg{Content: "Outage fix"})
	sendKey(m, "ctrl+s")
	if m.issueEditor == nil || !strings.Contains(m.issueEditor.errText, "Component is required") {
		t.Fatalf("expected inline required dynamic field error, got %q", m.issueEditor.errText)
	}

	m.Update(tea.PasteMsg{Content: "api"})
	failCmd := sendKey(m, "ctrl+s")
	pumpCmd(m, failCmd)
	if m.issueEditor == nil || m.issueEditor.submitting || !strings.Contains(m.issueEditor.errText, "tracker API 503") {
		t.Fatalf("expected API error inline with submitting cleared, got modal=%v err=%q", m.issueEditor != nil, m.issueEditor.errText)
	}
	if m.issueEditor.titleInput.Value() != "Outage fix" || m.issueEditor.fields[0].value() != "api" {
		t.Fatalf("expected draft preserved after API failure")
	}

	dispatchCmd := sendKey(m, "ctrl+d")
	pumpCmd(m, dispatchCmd)
	if m.issueEditor != nil {
		t.Fatalf("expected editor closed after Ctrl+D creation")
	}
	if m.wizard == nil || m.wizard.issue.ID != "T-88" {
		t.Fatalf("expected dispatch wizard opened for newly created issue T-88, got %+v", m.wizard)
	}
}

func TestIssueEditorRefusesWhenNoCreatableSources(t *testing.T) {
	m := newEditorTestModel(t)
	sendKey(m, "N")
	if m.issueEditor != nil {
		t.Fatalf("expected issue editor not to open when no creatable sources exist")
	}
	if !m.toastErr || !strings.Contains(m.toastText, "No issue source ready to create issues") {
		t.Fatalf("expected error toast, got %q (err=%v)", m.toastText, m.toastErr)
	}
}
