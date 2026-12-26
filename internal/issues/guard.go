package issues

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	maxLineField    = 512
	maxBodyField    = 256 << 10
	maxIssueLabels  = 50
	maxIssueComment = 500
)

var ansiSequence = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)?|\x1b[P^_X][^\x1b]*(?:\x1b\\)?|\x1b[@-Z\\-_]|\x{9b}[0-?]*[ -/]*[@-~]`)

type guardedProvider struct {
	inner Provider
	name  string
}

func guard(p Provider) Provider {
	if g, ok := p.(*guardedProvider); ok {
		return g
	}
	return &guardedProvider{inner: p, name: strings.ToLower(strings.TrimSpace(p.Name()))}
}

func Unwrap(p Provider) Provider {
	if g, ok := p.(*guardedProvider); ok {
		return g.inner
	}
	return p
}

func (g *guardedProvider) Name() string { return g.name }

func (g *guardedProvider) DisplayName() string {
	if name := SanitizeLine(g.inner.DisplayName()); name != "" {
		return name
	}
	return g.name
}

func (g *guardedProvider) Available() bool { return g.inner.Available() }

func (g *guardedProvider) StatusNote() string { return SanitizeLine(g.inner.StatusNote()) }

func (g *guardedProvider) Enabled(project model.Project) bool { return g.inner.Enabled(project) }

func (g *guardedProvider) MatchesID(id string) bool {
	return model.ValidIssueID(id) && g.inner.MatchesID(strings.TrimSpace(id))
}

func (g *guardedProvider) List(ctx context.Context, project model.Project, state string, limit int) ([]model.Issue, error) {
	items, err := g.inner.List(ctx, project, state, limit)
	if err != nil {
		return nil, g.wrapErr(err)
	}
	out := make([]model.Issue, 0, len(items))
	for _, it := range items {
		if clean, ok := g.cleanIssue(it, project); ok {
			out = append(out, clean)
		}
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (g *guardedProvider) Get(ctx context.Context, project model.Project, id string) (*model.IssueDetail, error) {
	if !model.ValidIssueID(id) {
		return nil, fmt.Errorf("invalid issue ID %q", SanitizeLine(id))
	}
	detail, err := g.inner.Get(ctx, project, strings.TrimSpace(id))
	if err != nil {
		return nil, g.wrapErr(err)
	}
	if detail == nil {
		return nil, fmt.Errorf("%s: issue %s not found", g.name, strings.TrimSpace(id))
	}
	return g.cleanDetail(detail, project, strings.TrimSpace(id))
}

func (g *guardedProvider) cleanDetail(detail *model.IssueDetail, project model.Project, ref string) (*model.IssueDetail, error) {
	if detail == nil {
		return nil, fmt.Errorf("%s returned an empty issue detail", g.name)
	}
	issue, ok := g.cleanIssue(detail.Issue, project)
	if !ok {
		if ref != "" {
			return nil, fmt.Errorf("%s returned an invalid issue ID for %s", g.name, ref)
		}
		return nil, fmt.Errorf("%s returned an invalid issue ID", g.name)
	}
	clean := &model.IssueDetail{
		Issue: issue,
		Type:  SanitizeLine(detail.Type),
		Body:  SanitizeText(detail.Body),
	}
	for i, c := range detail.Comments {
		if i >= maxIssueComment {
			break
		}
		clean.Comments = append(clean.Comments, model.IssueComment{
			Author:  SanitizeLine(c.Author),
			Created: SanitizeLine(c.Created),
			Body:    SanitizeText(c.Body),
		})
	}
	return clean, nil
}

func (g *guardedProvider) IssueClosed(ctx context.Context, project model.Project, id string) (bool, error) {
	if !model.ValidIssueID(id) {
		return false, fmt.Errorf("invalid issue ID %q", SanitizeLine(id))
	}
	closed, err := g.inner.IssueClosed(ctx, project, strings.TrimSpace(id))
	if err != nil {
		return false, g.wrapErr(err)
	}
	return closed, nil
}

func (g *guardedProvider) ValidateScope(ctx context.Context, scope string) (string, error) {
	scope = strings.TrimSpace(scope)
	if !ValidScope(scope) {
		return "", fmt.Errorf("invalid scope %q: use up to 128 printable characters", SanitizeLine(scope))
	}
	canonical, err := g.inner.ValidateScope(ctx, scope)
	if err != nil {
		return "", g.wrapErr(err)
	}
	canonical = strings.TrimSpace(canonical)
	if !ValidScope(canonical) {
		return "", fmt.Errorf("%s returned an invalid scope", g.name)
	}
	return canonical, nil
}

func (g *guardedProvider) wrapErr(err error) error {
	if errors.Is(err, ErrUnsupported) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &sanitizedError{err: err}
}

type sanitizedError struct{ err error }

func (e *sanitizedError) Error() string { return truncate(SanitizeLine(e.err.Error()), maxLineField) }

func (e *sanitizedError) Unwrap() error { return e.err }

func (g *guardedProvider) cleanIssue(it model.Issue, project model.Project) (model.Issue, bool) {
	id := strings.TrimPrefix(strings.TrimSpace(it.ID), "#")
	if !model.ValidIssueID(id) {
		return model.Issue{}, false
	}
	out := model.Issue{
		Source:  g.name,
		ID:      id,
		Title:   SanitizeLine(it.Title),
		State:   SanitizeLine(it.State),
		Author:  SanitizeLine(it.Author),
		Created: SanitizeLine(it.Created),
		URL:     SafeURL(it.URL),
		Project: project.Name,
	}
	for i, label := range it.Labels {
		if i >= maxIssueLabels {
			break
		}
		if clean := SanitizeLine(label); clean != "" {
			out.Labels = append(out.Labels, clean)
		}
	}
	cleanIssueMeta(&out, it)
	return out, true
}

func ValidScope(scope string) bool {
	if len(scope) > 128 {
		return false
	}
	for _, r := range scope {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func SanitizeLine(s string) string {
	s = ansiSequence.ReplaceAllString(s, "")
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t' || unicode.IsSpace(r):
			space = b.Len() > 0
		case !unicode.IsPrint(r):
		default:
			if space {
				b.WriteByte(' ')
				space = false
			}
			b.WriteRune(r)
		}
	}
	return truncate(b.String(), maxLineField)
}

func SanitizeText(s string) string {
	s = ansiSequence.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r == '\r':
			b.WriteByte('\n')
		case unicode.IsSpace(r):
			b.WriteByte(' ')
		case !unicode.IsPrint(r):
		default:
			b.WriteRune(r)
		}
	}
	return truncate(b.String(), maxBodyField)
}

func SafeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return ""
	}
	if SanitizeLine(raw) != raw {
		return ""
	}
	return u.String()
}

func truncate(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !isRuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }
