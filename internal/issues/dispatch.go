package issues

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Kareeme246/dispatch/internal/model"
)

var dispatchIdentifier = regexp.MustCompile(`^[Dd]-[0-9]+$`)

const (
	maxDispatchTitleRunes = 200
	maxDispatchBodyBytes  = 64 << 10
)

type IssueStore interface {
	CreateIssue(project string, draft model.IssueDraft, author string) (model.InternalIssue, error)
	GetIssue(project, id string) (model.InternalIssue, error)
	ListIssues(project, state string) ([]model.InternalIssue, error)
}

type DispatchProvider struct {
	store IssueStore
	now   func() time.Time
}

func NewDispatchProvider(st IssueStore) *DispatchProvider {
	if v := reflect.ValueOf(st); st != nil && v.Kind() == reflect.Pointer && v.IsNil() {
		st = nil
	}
	return &DispatchProvider{store: st, now: time.Now}
}

func (p *DispatchProvider) Name() string        { return model.SourceDispatch }
func (p *DispatchProvider) DisplayName() string { return "Dispatch" }
func (p *DispatchProvider) Available() bool     { return p.store != nil }

func (p *DispatchProvider) StatusNote() string {
	if p.store == nil {
		return "state store unavailable"
	}
	return ""
}

func (p *DispatchProvider) Enabled(model.Project) bool { return true }

func (p *DispatchProvider) MatchesID(id string) bool {
	return dispatchIdentifier.MatchString(strings.TrimSpace(id))
}

func (p *DispatchProvider) OwnsID(project model.Project, id string) bool {
	if p.store == nil || !p.MatchesID(id) {
		return false
	}
	_, err := p.store.GetIssue(project.Name, id)
	return err == nil
}

func (p *DispatchProvider) List(_ context.Context, project model.Project, state string, limit int) ([]model.Issue, error) {
	if p.store == nil {
		return nil, errors.New("dispatch issues are unavailable: state store not open")
	}
	state = strings.ToLower(strings.TrimSpace(state))
	switch state {
	case "", model.IssueStateOpen:
		state = model.IssueStateOpen
	case model.IssueStateClosed, "all":
	default:
		return nil, fmt.Errorf("invalid issue state %q (use open, closed or all)", state)
	}
	items, err := p.store.ListIssues(project.Name, state)
	if err != nil {
		return nil, err
	}
	now := p.now()
	out := make([]model.Issue, 0, len(items))
	for _, it := range items {
		out = append(out, p.toIssue(it, project, now))
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (p *DispatchProvider) Get(_ context.Context, project model.Project, id string) (*model.IssueDetail, error) {
	if p.store == nil {
		return nil, errors.New("dispatch issues are unavailable: state store not open")
	}
	it, err := p.store.GetIssue(project.Name, id)
	if err != nil {
		return nil, fmt.Errorf("dispatch issue %s not found in project %s", strings.TrimSpace(id), project.Name)
	}
	return &model.IssueDetail{
		Issue: p.toIssue(it, project, p.now()),
		Body:  it.Body,
	}, nil
}

func DispatchCreateSchema() CreateSchema {
	return CreateSchema{
		SchemaVersion: CreateSchemaVersion,
		Source:        model.SourceDispatch,
		DisplayName:   "Dispatch",
	}
}

func (p *DispatchProvider) CreateSchema(context.Context, model.Project) (CreateSchema, error) {
	return DispatchCreateSchema(), nil
}

func (p *DispatchProvider) Create(_ context.Context, project model.Project, req CreateIssueRequest) (*model.IssueDetail, error) {
	if p.store == nil {
		return nil, errors.New("dispatch issues are unavailable: state store not open")
	}
	if len(req.Labels) > 0 || req.Priority != "" || len(req.Assignees) > 0 || len(req.Fields) > 0 {
		return nil, errors.New("dispatch issues take only a title and a description")
	}
	draft, err := NormalizeDispatchDraft(model.IssueDraft{Title: req.Title, Body: req.Body})
	if err != nil {
		return nil, err
	}
	it, err := p.store.CreateIssue(project.Name, draft, currentUsername())
	if err != nil {
		return nil, err
	}
	return &model.IssueDetail{Issue: p.toIssue(it, project, p.now()), Body: it.Body}, nil
}

func NormalizeDispatchDraft(draft model.IssueDraft) (model.IssueDraft, error) {
	title := SanitizeLine(draft.Title)
	body := strings.TrimSpace(SanitizeText(draft.Body))
	switch {
	case title == "":
		return model.IssueDraft{}, errors.New("issue title is required")
	case utf8.RuneCountInString(title) > maxDispatchTitleRunes:
		return model.IssueDraft{}, fmt.Errorf("issue title is longer than %d characters", maxDispatchTitleRunes)
	case len(body) > maxDispatchBodyBytes:
		return model.IssueDraft{}, fmt.Errorf("issue description is larger than %d KiB", maxDispatchBodyBytes>>10)
	}
	return model.IssueDraft{Title: title, Body: body}, nil
}

func currentUsername() string {
	if u, err := user.Current(); err == nil && strings.TrimSpace(u.Username) != "" {
		return u.Username
	}
	return strings.TrimSpace(os.Getenv("USER"))
}

func (p *DispatchProvider) IssueClosed(_ context.Context, project model.Project, id string) (bool, error) {
	if p.store == nil {
		return false, ErrUnsupported
	}
	it, err := p.store.GetIssue(project.Name, id)
	if err != nil {
		return false, err
	}
	return it.Closed(), nil
}

func (p *DispatchProvider) ValidateScope(context.Context, string) (string, error) {
	return "", errors.New("dispatch issues are always on and take no scope")
}

func (p *DispatchProvider) toIssue(it model.InternalIssue, project model.Project, now time.Time) model.Issue {
	return model.Issue{
		Source:  model.SourceDispatch,
		ID:      it.ID,
		Title:   it.Title,
		State:   it.State,
		Author:  it.Author,
		Created: relativeTime(it.CreatedAt, now),
		Project: project.Name,
	}
}

func IsInternal(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), model.SourceDispatch)
}
