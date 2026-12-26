package issues

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	LinearEndpoint = "https://api.linear.app/graphql"
	linearMaxPage  = 250
	linearMaxBody  = 8 << 20
)

var (
	linearIdentifier  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-[0-9]+$`)
	linearClosedTypes = []string{"completed", "canceled", "duplicate"}
	ErrLinearNoKey    = errors.New("no Linear API key: set " + config.LinearAPIKeyEnv + " or linear.api_key in config.yaml")
)

const linearIssueFields = `identifier title url createdAt
      state { name type }
      creator { name displayName }
      assignee { name displayName }
      priority priorityLabel
      labels { nodes { name color } }`

const linearListQuery = `query DispatchIssues($filter: IssueFilter, $first: Int) {
  issues(filter: $filter, first: $first) {
    nodes {
      ` + linearIssueFields + `
    }
  }
}`

const linearIssueQuery = `query DispatchIssue($id: String!) {
  issue(id: $id) {
    ` + linearIssueFields + `
    description
    comments(first: 100) {
      nodes { body createdAt user { name displayName } }
    }
  }
}`

const linearStateQuery = `query DispatchIssueState($id: String!) {
  issue(id: $id) { state { type } }
}`

const linearTeamQuery = `query DispatchTeam($key: String!) {
  teams(filter: { key: { eqIgnoreCase: $key } }) {
    nodes { key }
  }
}`

const linearProjectsQuery = `query DispatchProjects($first: Int) {
  projects(first: $first) {
    nodes {
      id
      name
      slugId
      state
      teams(first: 10) {
        nodes { id key name }
      }
    }
  }
}`

const linearWorkspaceScopesQuery = `query DispatchWorkspaceScopes($first: Int) {
  teams(first: $first) {
    nodes { id key name }
  }
  projects(first: $first) {
    nodes {
      id
      name
      slugId
      state
      teams(first: 10) {
        nodes { id key name }
      }
    }
  }
}`

type linearTeamNode struct {
	ID   string `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name"`
}

type linearProjectNode struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	SlugID string `json:"slugId"`
	State  string `json:"state"`
	Teams  struct {
		Nodes []linearTeamNode `json:"nodes"`
	} `json:"teams"`
}

func parseLinearScope(scope string) (teamKey string, projectName string) {
	s := strings.TrimSpace(scope)
	if s == "" {
		return "", ""
	}
	if len(s) >= len("project:") && strings.EqualFold(s[:len("project:")], "project:") {
		return "", strings.TrimSpace(s[len("project:"):])
	}
	if t, p, ok := strings.Cut(s, "/"); ok {
		return strings.TrimSpace(t), strings.TrimSpace(p)
	}
	return s, ""
}

type LinearProvider struct {
	mu        sync.Mutex
	apiKey    string
	keyOrigin string
	tokenPath string
	oauth     *LinearOAuthClient
	endpoint  string
	client    *http.Client
	now       func() time.Time
}

func NewLinearProvider(cfg *config.Config) *LinearProvider {
	p := &LinearProvider{
		endpoint: LinearEndpoint,
		client: &http.Client{
			Timeout: 20 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		now: time.Now,
	}
	if cfg != nil {
		p.apiKey, p.keyOrigin = cfg.LinearAPIKey()
		p.tokenPath = cfg.LinearOAuthTokenPath()
		p.oauth = NewLinearOAuthClient(cfg)
		if raw := strings.TrimSpace(cfg.Linear.APIURL); raw != "" {
			p.endpoint = raw
		}
	}
	return p
}

func checkLinearEndpoint(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid linear.api_url %q", raw)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" {
		if ip := net.ParseIP(u.Hostname()); (ip != nil && ip.IsLoopback()) || u.Hostname() == "localhost" {
			return nil
		}
	}
	return fmt.Errorf("linear.api_url must use https (got %q): the API key is sent with every request", raw)
}

func (l *LinearProvider) Name() string {
	return model.SourceLinear
}

func (l *LinearProvider) Available() bool {
	if l.apiKey != "" {
		return true
	}
	tok, err := LoadLinearOAuthToken(l.tokenPath)
	if err != nil {
		return false
	}
	now := l.now()
	return tok.Valid(now) || (tok.CanRefresh() && l.oauth.Configured())
}

func (l *LinearProvider) DisplayName() string {
	return "Linear"
}

func (l *LinearProvider) Enabled(project model.Project) bool {
	scope, _ := project.SourceScope(model.SourceLinear)
	team, proj := parseLinearScope(scope)
	return team != "" || proj != ""
}

func (l *LinearProvider) MatchesID(id string) bool {
	return linearIdentifier.MatchString(strings.TrimSpace(id))
}

func (l *LinearProvider) ValidateScope(ctx context.Context, scope string) (string, error) {
	s := strings.TrimSpace(scope)
	if s == "" {
		return "", errors.New("linear scope is required (use TEAM, TEAM/Project, or project:Name)")
	}
	if len(s) >= len("project:") && strings.EqualFold(s[:len("project:")], "project:") {
		projRef := strings.TrimSpace(s[len("project:"):])
		proj, err := l.lookupProject(ctx, projRef, "")
		if err != nil {
			return "", err
		}
		return "project:" + proj.Name, nil
	}
	if teamRef, projRef, ok := strings.Cut(s, "/"); ok {
		teamKey, err := l.LookupTeam(ctx, teamRef)
		if err != nil {
			return "", err
		}
		proj, err := l.lookupProject(ctx, projRef, teamKey)
		if err != nil {
			return "", err
		}
		return teamKey + "/" + proj.Name, nil
	}
	teamKey, teamErr := l.LookupTeam(ctx, s)
	if teamErr == nil {
		return teamKey, nil
	}
	if !strings.Contains(teamErr.Error(), "no Linear team") {
		return "", teamErr
	}
	proj, projErr := l.lookupProject(ctx, s, "")
	if projErr == nil {
		if len(proj.Teams.Nodes) == 1 && strings.TrimSpace(proj.Teams.Nodes[0].Key) != "" {
			return strings.TrimSpace(proj.Teams.Nodes[0].Key) + "/" + proj.Name, nil
		}
		return "project:" + proj.Name, nil
	}
	return "", fmt.Errorf("no Linear team or project matching %q (use TEAM, TEAM/Project, or project:Name)", s)
}

func (l *LinearProvider) StatusNote() string {
	if l.apiKey != "" {
		return "Linear issues via the Linear API (key from " + l.keyOrigin + ")"
	}
	if tok, err := LoadLinearOAuthToken(l.tokenPath); err == nil {
		now := l.now()
		if tok.Valid(now) || (tok.CanRefresh() && l.oauth.Configured()) {
			return "Linear issues via Linear OAuth"
		}
	}
	return "set " + config.LinearAPIKeyEnv + " or linear.api_key in config.yaml"
}

func (l *LinearProvider) List(ctx context.Context, project model.Project, state string, limit int) ([]model.Issue, error) {
	scope, _ := project.SourceScope(model.SourceLinear)
	team, projName := parseLinearScope(scope)
	if team == "" && projName == "" {
		return nil, fmt.Errorf("project %q has no Linear team or project scope", project.Name)
	}
	filter := map[string]any{}
	if team != "" {
		filter["team"] = map[string]any{"key": map[string]any{"eqIgnoreCase": team}}
	}
	if projName != "" {
		filter["project"] = map[string]any{"name": map[string]any{"eqIgnoreCase": projName}}
	}
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "", "open":
		filter["state"] = map[string]any{"type": map[string]any{"nin": linearClosedTypes}}
	case "closed":
		filter["state"] = map[string]any{"type": map[string]any{"in": linearClosedTypes}}
	case "all":
	default:
		return nil, fmt.Errorf("invalid issue state %q (valid: open, closed, all)", state)
	}
	if limit <= 0 {
		limit = 30
	}
	limit = min(limit, linearMaxPage)

	var data struct {
		Issues struct {
			Nodes []linearIssue `json:"nodes"`
		} `json:"issues"`
	}
	if err := l.query(ctx, linearListQuery, map[string]any{"filter": filter, "first": limit}, &data); err != nil {
		return nil, err
	}
	now := l.now()
	out := make([]model.Issue, 0, len(data.Issues.Nodes))
	for _, n := range data.Issues.Nodes {
		out = append(out, n.toIssue(project, now))
	}
	return out, nil
}

func (l *LinearProvider) Get(ctx context.Context, project model.Project, id string) (*model.IssueDetail, error) {
	ident, err := linearIssueID(id)
	if err != nil {
		return nil, err
	}
	var data struct {
		Issue *linearIssue `json:"issue"`
	}
	if err := l.query(ctx, linearIssueQuery, map[string]any{"id": ident}, &data); err != nil {
		return nil, notFound(err, ident)
	}
	if data.Issue == nil {
		return nil, fmt.Errorf("linear issue %s not found", ident)
	}
	now := l.now()
	detail := &model.IssueDetail{
		Issue: data.Issue.toIssue(project, now),
		Body:  data.Issue.Description,
	}
	comments := append([]linearComment(nil), data.Issue.Comments.Nodes...)
	sort.SliceStable(comments, func(i, j int) bool { return comments[i].CreatedAt.Before(comments[j].CreatedAt) })
	for _, c := range comments {
		detail.Comments = append(detail.Comments, model.IssueComment{
			Author:  c.User.handle(),
			Created: relativeTime(c.CreatedAt, now),
			Body:    c.Body,
		})
	}
	return detail, nil
}

func (l *LinearProvider) IssueClosed(ctx context.Context, _ model.Project, id string) (bool, error) {
	ident, err := linearIssueID(id)
	if err != nil {
		return false, err
	}
	var data struct {
		Issue *struct {
			State linearState `json:"state"`
		} `json:"issue"`
	}
	if err := l.query(ctx, linearStateQuery, map[string]any{"id": ident}, &data); err != nil {
		return false, notFound(err, ident)
	}
	if data.Issue == nil {
		return false, fmt.Errorf("linear issue %s not found", ident)
	}
	return data.Issue.State.closed(), nil
}

func (l *LinearProvider) LookupTeam(ctx context.Context, key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", errors.New("linear team key is required")
	}
	var data struct {
		Teams struct {
			Nodes []struct {
				Key string `json:"key"`
			} `json:"nodes"`
		} `json:"teams"`
	}
	if err := l.query(ctx, linearTeamQuery, map[string]any{"key": key}, &data); err != nil {
		return "", err
	}
	if len(data.Teams.Nodes) == 0 {
		return "", fmt.Errorf("no Linear team with key %q", key)
	}
	return data.Teams.Nodes[0].Key, nil
}

func (l *LinearProvider) lookupProject(ctx context.Context, nameOrSlug string, teamKey string) (linearProjectNode, error) {
	ref := strings.TrimSpace(nameOrSlug)
	if ref == "" {
		return linearProjectNode{}, errors.New("linear project name is required")
	}
	var data struct {
		Projects struct {
			Nodes []linearProjectNode `json:"nodes"`
		} `json:"projects"`
	}
	if err := l.query(ctx, linearProjectsQuery, map[string]any{"first": 100}, &data); err != nil {
		return linearProjectNode{}, err
	}
	for _, p := range data.Projects.Nodes {
		if !strings.EqualFold(strings.TrimSpace(p.Name), ref) && !strings.EqualFold(strings.TrimSpace(p.SlugID), ref) {
			continue
		}
		if teamKey != "" && len(p.Teams.Nodes) > 0 && !linearProjectHasTeam(p, teamKey) {
			continue
		}
		p.Name = strings.TrimSpace(p.Name)
		return p, nil
	}
	if teamKey != "" {
		return linearProjectNode{}, fmt.Errorf("no Linear project %q in team %s", ref, teamKey)
	}
	return linearProjectNode{}, fmt.Errorf("no Linear project matching %q", ref)
}

func linearProjectHasTeam(p linearProjectNode, teamKey string) bool {
	for _, t := range p.Teams.Nodes {
		if strings.EqualFold(strings.TrimSpace(t.Key), teamKey) {
			return true
		}
	}
	return false
}

func (l *LinearProvider) ListScopes(ctx context.Context) ([]ScopeOption, error) {
	var data struct {
		Teams struct {
			Nodes []linearTeamNode `json:"nodes"`
		} `json:"teams"`
		Projects struct {
			Nodes []linearProjectNode `json:"nodes"`
		} `json:"projects"`
	}
	if err := l.query(ctx, linearWorkspaceScopesQuery, map[string]any{"first": 100}, &data); err != nil {
		return nil, err
	}

	projects := append([]linearProjectNode(nil), data.Projects.Nodes...)
	sort.Slice(projects, func(i, j int) bool {
		return strings.ToLower(projects[i].Name) < strings.ToLower(projects[j].Name)
	})
	teams := append([]linearTeamNode(nil), data.Teams.Nodes...)
	sort.Slice(teams, func(i, j int) bool {
		return strings.ToLower(teams[i].Key) < strings.ToLower(teams[j].Key)
	})

	out := make([]ScopeOption, 0, len(projects)+len(teams))
	for _, p := range projects {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(p.State), "canceled") {
			continue
		}
		keys := make([]string, 0, len(p.Teams.Nodes))
		for _, t := range p.Teams.Nodes {
			if k := strings.TrimSpace(t.Key); k != "" {
				keys = append(keys, k)
			}
		}
		scope := "project:" + name
		label := "project: " + name
		if len(keys) == 1 {
			scope = keys[0] + "/" + name
			label = fmt.Sprintf("project: %s · team %s", name, keys[0])
		} else if len(keys) > 1 {
			label = fmt.Sprintf("project: %s · teams %s", name, strings.Join(keys, ", "))
		}
		out = append(out, ScopeOption{
			Scope: scope,
			Label: label,
			Kind:  "project",
		})
	}
	for _, t := range teams {
		key := strings.TrimSpace(t.Key)
		if key == "" {
			continue
		}
		label := "team: " + key
		if name := strings.TrimSpace(t.Name); name != "" && !strings.EqualFold(name, key) {
			label = fmt.Sprintf("team: %s — %s", key, name)
		}
		out = append(out, ScopeOption{
			Scope: key,
			Label: label,
			Kind:  "team",
		})
	}
	return out, nil
}

type linearGraphQLError struct {
	Message    string `json:"message"`
	Extensions struct {
		Code                   string `json:"code"`
		Type                   string `json:"type"`
		UserPresentableMessage string `json:"userPresentableMessage"`
	} `json:"extensions"`
}

func (e linearGraphQLError) text() string {
	if msg := strings.TrimSpace(e.Extensions.UserPresentableMessage); msg != "" {
		return msg
	}
	return strings.TrimSpace(e.Message)
}

func (e linearGraphQLError) authFailure() bool {
	code := strings.ToUpper(e.Extensions.Code)
	return code == "AUTHENTICATION_ERROR" || strings.EqualFold(e.Extensions.Type, "authentication error")
}

func (e linearGraphQLError) missingEntity() bool {
	return strings.Contains(strings.ToLower(e.Message), "entity not found")
}

type linearAPIError struct {
	status int
	errors []linearGraphQLError
}

func (e *linearAPIError) Error() string {
	for _, ge := range e.errors {
		if ge.authFailure() {
			return "linear api: the API key was rejected (" + ge.text() + ")"
		}
	}
	switch e.status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Sprintf("linear api: the API key was rejected (HTTP %d)", e.status)
	case http.StatusTooManyRequests:
		return "linear api: rate limited, try again shortly"
	}
	msgs := make([]string, 0, len(e.errors))
	for _, ge := range e.errors {
		if t := ge.text(); t != "" {
			msgs = append(msgs, t)
		}
	}
	if len(msgs) > 0 {
		return "linear api: " + strings.Join(msgs, "; ")
	}
	return fmt.Sprintf("linear api: HTTP %d", e.status)
}

func notFound(err error, ident string) error {
	var apiErr *linearAPIError
	if errors.As(err, &apiErr) {
		for _, ge := range apiErr.errors {
			if ge.missingEntity() {
				return fmt.Errorf("linear issue %s not found", ident)
			}
		}
	}
	return err
}

func (l *LinearProvider) authHeader(ctx context.Context) (string, error) {
	if l.apiKey != "" {
		return l.apiKey, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	tok, err := LoadLinearOAuthToken(l.tokenPath)
	if err != nil {
		return "", ErrLinearNoKey
	}
	now := l.now()
	if tok.NeedsRefresh(now) {
		if tok.CanRefresh() && l.oauth.Configured() {
			refreshed, rerr := l.oauth.Refresh(ctx, tok.RefreshToken)
			if rerr != nil {
				if !tok.Valid(now) {
					return "", fmt.Errorf("refresh linear oauth token: %w", rerr)
				}
			} else {
				tok = refreshed
			}
		} else if !tok.Valid(now) {
			return "", errors.New("linear oauth token expired: sign in again or set " + config.LinearAPIKeyEnv)
		}
	}
	return "Bearer " + strings.TrimSpace(tok.AccessToken), nil
}

func (l *LinearProvider) query(ctx context.Context, query string, vars map[string]any, out any) error {
	auth, err := l.authHeader(ctx)
	if err != nil {
		return err
	}
	if err := checkLinearEndpoint(l.endpoint); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return fmt.Errorf("encode linear query: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build linear request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	resp, err := l.client.Do(req)
	if err != nil {
		return fmt.Errorf("linear api: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, linearMaxBody))
	if err != nil {
		return fmt.Errorf("linear api: read response: %w", err)
	}
	var envelope struct {
		Data   json.RawMessage      `json:"data"`
		Errors []linearGraphQLError `json:"errors"`
	}
	decodeErr := json.Unmarshal(raw, &envelope)
	if resp.StatusCode != http.StatusOK || len(envelope.Errors) > 0 {
		return &linearAPIError{status: resp.StatusCode, errors: envelope.Errors}
	}
	if decodeErr != nil {
		return fmt.Errorf("linear api: decode response: %w", decodeErr)
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("linear api: decode data: %w", err)
	}
	return nil
}

func linearIssueID(id string) (string, error) {
	ident := strings.ToUpper(strings.TrimSpace(id))
	if !linearIdentifier.MatchString(ident) {
		return "", fmt.Errorf("%q is not a Linear issue ID (expected TEAM-123)", strings.TrimSpace(id))
	}
	return ident, nil
}

type linearUser struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

func (u *linearUser) handle() string {
	if u == nil {
		return ""
	}
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Name
}

type linearState struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

func (s linearState) closed() bool {
	for _, t := range linearClosedTypes {
		if strings.EqualFold(s.Type, t) {
			return true
		}
	}
	return false
}

type linearComment struct {
	Body      string      `json:"body"`
	CreatedAt time.Time   `json:"createdAt"`
	User      *linearUser `json:"user"`
}

type linearIssue struct {
	Identifier  string      `json:"identifier"`
	Title       string      `json:"title"`
	URL         string      `json:"url"`
	CreatedAt   time.Time   `json:"createdAt"`
	Description string      `json:"description"`
	State       linearState `json:"state"`
	Creator     *linearUser `json:"creator"`
	Assignee    *linearUser `json:"assignee"`
	Priority    float64     `json:"priority"`
	PriorityTag string      `json:"priorityLabel"`
	Labels      struct {
		Nodes []struct {
			Name  string `json:"name"`
			Color string `json:"color"`
		} `json:"nodes"`
	} `json:"labels"`
	Comments struct {
		Nodes []linearComment `json:"nodes"`
	} `json:"comments"`
}

func (n linearIssue) toIssue(project model.Project, now time.Time) model.Issue {
	issue := model.Issue{
		Source:  model.SourceLinear,
		ID:      n.Identifier,
		Title:   n.Title,
		State:   n.State.Name,
		Author:  n.Creator.handle(),
		Created: relativeTime(n.CreatedAt, now),
		URL:     n.URL,
		Project: project.Name,

		Assignee:  n.Assignee.handle(),
		Priority:  int(n.Priority),
		StateType: n.State.Type,
	}
	if issue.Priority > 0 {
		issue.PriorityLabel = n.PriorityTag
	}
	for _, label := range n.Labels.Nodes {
		if name := strings.TrimSpace(label.Name); name != "" {
			issue.Labels = append(issue.Labels, name)
			setLabelColor(&issue, name, label.Color)
		}
	}
	return issue
}

func relativeTime(t time.Time, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dmo ago", int(d/(30*24*time.Hour)))
	default:
		return fmt.Sprintf("%dy ago", int(d/(365*24*time.Hour)))
	}
}
