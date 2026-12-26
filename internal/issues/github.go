package issues

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/model"
)

type GitHubProvider struct {
	runner execx.Runner
	binary string
}

func NewGitHubProvider(runner execx.Runner) *GitHubProvider {
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	return &GitHubProvider{
		runner: runner,
		binary: "gh-axi",
	}
}

func (g *GitHubProvider) Name() string {
	return "github"
}

func (g *GitHubProvider) Available() bool {
	_, err := g.runner.LookPath(g.binary)
	return err == nil
}

func (g *GitHubProvider) DisplayName() string {
	return "GitHub"
}

func (g *GitHubProvider) MatchesID(id string) bool {
	return githubIssueNumber(id) != ""
}

func (g *GitHubProvider) IssueClosed(context.Context, model.Project, string) (bool, error) {
	return false, ErrUnsupported
}

func parseGitHubScope(scope string) (owner, repo string, disabled bool, ok bool) {
	s := strings.TrimSpace(scope)
	if strings.EqualFold(s, "off") || strings.EqualFold(s, "none") {
		return "", "", true, true
	}
	o, r, hasSlash := strings.Cut(s, "/")
	o = strings.TrimSpace(o)
	r = strings.TrimSpace(r)
	if !hasSlash || o == "" || r == "" || strings.ContainsAny(o, "/ \t\r\n") || strings.ContainsAny(r, "/ \t\r\n") {
		return "", "", false, false
	}
	return o, r, false, true
}

func githubTargetRepo(project model.Project) (owner, repo string, ok bool) {
	if scope, set := project.SourceScope(model.SourceGitHub); set && scope != "" {
		o, r, disabled, valid := parseGitHubScope(scope)
		if disabled || !valid {
			return "", "", false
		}
		return o, r, true
	}
	o := strings.TrimSpace(project.Owner)
	r := strings.TrimSpace(project.Repo)
	if o == "" || r == "" {
		return "", "", false
	}
	return o, r, true
}

func (g *GitHubProvider) ValidateScope(_ context.Context, scope string) (string, error) {
	o, r, disabled, ok := parseGitHubScope(scope)
	if !ok {
		return "", fmt.Errorf("invalid GitHub scope %q (expected owner/repo or off)", strings.TrimSpace(scope))
	}
	if disabled {
		return "off", nil
	}
	return o + "/" + r, nil
}

func githubIssueNumber(id string) string {
	clean := strings.TrimPrefix(strings.TrimSpace(id), "#")
	n, err := strconv.Atoi(clean)
	if err != nil || n <= 0 || strconv.Itoa(n) != clean {
		return ""
	}
	return clean
}

func (g *GitHubProvider) Enabled(project model.Project) bool {
	_, _, ok := githubTargetRepo(project)
	return ok
}

func (g *GitHubProvider) StatusNote() string {
	if g.Available() {
		return "GitHub issues via gh-axi"
	}
	return "gh-axi not found in PATH"
}

func (g *GitHubProvider) List(ctx context.Context, project model.Project, state string, limit int) ([]model.Issue, error) {
	owner, repo, ok := githubTargetRepo(project)
	if !ok {
		return nil, fmt.Errorf("project %q is missing GitHub owner/repo metadata", project.Name)
	}
	state = strings.TrimSpace(state)
	if state == "" {
		state = "open"
	}
	if limit <= 0 {
		limit = 30
	}
	args := []string{
		"issue", "list",
		"-R", owner + "/" + repo,
		"--state", state,
		"--limit", strconv.Itoa(limit),
	}
	if project.GitHost != "" && !strings.EqualFold(project.GitHost, "github.com") {
		args = append(args, "--hostname", project.GitHost)
	}
	stdout, stderr, err := g.runner.Run(ctx, "", g.binary, args...)
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg != "" {
			return nil, fmt.Errorf("gh-axi issue list failed: %s: %w", msg, err)
		}
		return nil, fmt.Errorf("gh-axi issue list failed: %w", err)
	}
	found, err := parseIssueList(string(stdout), project)
	if err != nil || len(found) == 0 {
		return found, err
	}
	applyListMeta(found, g.listMeta(ctx, project, state, limit))
	return found, nil
}

func (g *GitHubProvider) Get(ctx context.Context, project model.Project, id string) (*model.IssueDetail, error) {
	owner, repo, ok := githubTargetRepo(project)
	if !ok {
		return nil, fmt.Errorf("project %q is missing GitHub owner/repo metadata", project.Name)
	}
	cleanID := githubIssueNumber(id)
	if cleanID == "" {
		return nil, fmt.Errorf("%q is not a GitHub issue number", strings.TrimSpace(id))
	}
	args := []string{
		"issue", "view", cleanID,
		"-R", owner + "/" + repo,
		"--comments", "--full",
	}
	if project.GitHost != "" && !strings.EqualFold(project.GitHost, "github.com") {
		args = append(args, "--hostname", project.GitHost)
	}
	stdout, stderr, err := g.runner.Run(ctx, "", g.binary, args...)
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg != "" {
			return nil, fmt.Errorf("gh-axi issue view %s failed: %s: %w", cleanID, msg, err)
		}
		return nil, fmt.Errorf("gh-axi issue view %s failed: %w", cleanID, err)
	}
	detail, err := parseIssueDetail(string(stdout), project, cleanID)
	if err != nil {
		return nil, err
	}
	g.enrichDetail(ctx, project, cleanID, detail)
	return detail, nil
}

func parseIssueList(raw string, project model.Project) ([]model.Issue, error) {
	lines := splitLines(raw)
	issues := make([]model.Issue, 0)
	var cols []string
	inTable := false

	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !isIndented(line) {
			inTable = false
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "issues") {
				if strings.HasSuffix(trimmed, "[]") || strings.Contains(trimmed, "issues[0]") {
					return []model.Issue{}, nil
				}
				if strings.HasSuffix(trimmed, ":") {
					cols = parseHeaderColumns(trimmed)
					if len(cols) == 0 {
						cols = []string{"number", "title", "state", "author", "created"}
					}
					inTable = true
				}
			}
			continue
		}
		if !inTable {
			continue
		}
		fields, err := parseTOONRow(line)
		if err != nil {
			return nil, fmt.Errorf("parse issue list row %q: %w", strings.TrimSpace(line), err)
		}
		if len(fields) == 0 {
			continue
		}
		item := model.Issue{
			Source:  "github",
			Project: project.Name,
		}
		for i, col := range cols {
			if i >= len(fields) {
				break
			}
			val := strings.TrimSpace(fields[i])
			switch col {
			case "number", "id":
				item.ID = strings.TrimPrefix(val, "#")
			case "title":
				item.Title = val
			case "state":
				item.State = val
			case "author":
				item.Author = val
			case "created":
				item.Created = val
			case "url":
				item.URL = val
			case "labels":
				item.Labels = parseLabelsValue(val)
			}
		}
		if item.ID == "" {
			continue
		}
		if item.URL == "" {
			item.URL = issueURL(project, item.ID)
		}
		issues = append(issues, item)
	}
	return issues, nil
}

func parseIssueDetail(raw string, project model.Project, fallbackID string) (*model.IssueDetail, error) {
	lines := splitLines(raw)
	detail := &model.IssueDetail{
		Issue: model.Issue{
			Source:  "github",
			ID:      fallbackID,
			Project: project.Name,
		},
	}

	section := ""
	var commentCols []string
	var currentComment *model.IssueComment
	inIssueLabels := false
	foundIssue := false

	flushComment := func() {
		if currentComment != nil {
			if currentComment.Author != "" || currentComment.Created != "" || currentComment.Body != "" {
				detail.Comments = append(detail.Comments, *currentComment)
			}
			currentComment = nil
		}
	}

	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !isIndented(line) {
			flushComment()
			inIssueLabels = false
			section = ""
			trimmed := strings.TrimSpace(line)
			switch {
			case trimmed == "issue:":
				section = "issue"
				foundIssue = true
			case strings.HasPrefix(trimmed, "comments"):
				switch {
				case strings.HasSuffix(trimmed, "[]") || strings.Contains(trimmed, "comments[0]"):
					section = ""
				case strings.Contains(trimmed, "{") && strings.HasSuffix(trimmed, ":"):
					commentCols = parseHeaderColumns(trimmed)
					if len(commentCols) == 0 {
						commentCols = []string{"author", "created", "body"}
					}
					section = "comments_table"
				case strings.HasSuffix(trimmed, ":"):
					section = "comments_list"
				}
			}
			continue
		}

		switch section {
		case "issue":
			indent := leadingSpaces(line)
			trimmed := strings.TrimSpace(line)
			if inIssueLabels && indent >= 4 {
				label := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
				label = unquoteTOONValue(label)
				if label != "" {
					detail.Labels = append(detail.Labels, label)
				}
				continue
			}
			inIssueLabels = false
			if strings.HasPrefix(trimmed, "labels[") && strings.HasSuffix(trimmed, ":") {
				inIssueLabels = true
				continue
			}
			k, v, ok := splitKV(trimmed)
			if !ok {
				continue
			}
			switch k {
			case "number", "id":
				detail.ID = strings.TrimPrefix(unquoteTOONValue(v), "#")
			case "title":
				detail.Title = unquoteTOONValue(v)
			case "state":
				detail.State = unquoteTOONValue(v)
			case "author":
				detail.Author = unquoteTOONValue(v)
			case "created":
				detail.Created = unquoteTOONValue(v)
			case "type":
				detail.Type = unquoteTOONValue(v)
			case "url":
				detail.URL = unquoteTOONValue(v)
			case "labels":
				detail.Labels = parseLabelsValue(v)
			case "body":
				detail.Body = unquoteTOONValue(v)
			}

		case "comments_table":
			fields, err := parseTOONRow(line)
			if err != nil {
				return nil, fmt.Errorf("parse comment row %q: %w", strings.TrimSpace(line), err)
			}
			if len(fields) == 0 {
				continue
			}
			var c model.IssueComment
			for i, col := range commentCols {
				if i >= len(fields) {
					break
				}
				val := fields[i]
				switch col {
				case "author":
					c.Author = strings.TrimSpace(val)
				case "created":
					c.Created = strings.TrimSpace(val)
				case "body":
					c.Body = val
				}
			}
			if c.Author != "" || c.Created != "" || c.Body != "" {
				detail.Comments = append(detail.Comments, c)
			}

		case "comments_list":
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "- ") {
				flushComment()
				currentComment = &model.IssueComment{}
				trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
			}
			k, v, ok := splitKV(trimmed)
			if !ok {
				continue
			}
			if currentComment == nil {
				currentComment = &model.IssueComment{}
			} else if k == "author" && (currentComment.Author != "" || currentComment.Body != "") {
				flushComment()
				currentComment = &model.IssueComment{}
			}
			switch k {
			case "author":
				currentComment.Author = unquoteTOONValue(v)
			case "created":
				currentComment.Created = unquoteTOONValue(v)
			case "body":
				currentComment.Body = unquoteTOONValue(v)
			}
		}
	}
	flushComment()

	if !foundIssue {
		return nil, fmt.Errorf("unexpected gh-axi issue view output for issue %s", fallbackID)
	}
	if detail.URL == "" && detail.ID != "" {
		detail.URL = issueURL(project, detail.ID)
	}
	return detail, nil
}

func issueURL(project model.Project, id string) string {
	host := strings.TrimSpace(project.GitHost)
	if host == "" {
		host = "github.com"
	}
	owner, repo, ok := githubTargetRepo(project)
	if !ok {
		owner, repo = project.Owner, project.Repo
	}
	return fmt.Sprintf("https://%s/%s/%s/issues/%s", host, owner, repo, id)
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Split(s, "\n")
}

func isIndented(line string) bool {
	return strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
}

func leadingSpaces(line string) int {
	n := 0
	for _, r := range line {
		switch r {
		case ' ':
			n++
		case '\t':
			n += 2
		default:
			return n
		}
	}
	return n
}

func parseHeaderColumns(header string) []string {
	start := strings.IndexByte(header, '{')
	end := strings.IndexByte(header, '}')
	if start < 0 || end <= start+1 {
		return nil
	}
	parts := strings.Split(header[start+1:end], ",")
	cols := make([]string, 0, len(parts))
	for _, p := range parts {
		c := strings.TrimSpace(p)
		if c != "" {
			cols = append(cols, c)
		}
	}
	return cols
}

func splitKV(line string) (string, string, bool) {
	idx := strings.IndexByte(line, ':')
	if idx <= 0 {
		return "", "", false
	}
	return strings.TrimSpace(line[:idx]), strings.TrimSpace(line[idx+1:]), true
}

func unquoteTOONValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
		return v
	}
	if unquoted, err := strconv.Unquote(v); err == nil {
		return unquoted
	}
	var decoded string
	if err := json.Unmarshal([]byte(v), &decoded); err == nil {
		return decoded
	}
	r := csv.NewReader(strings.NewReader(v))
	if rec, err := r.Read(); err == nil && len(rec) == 1 {
		return rec[0]
	}
	return v[1 : len(v)-1]
}

func parseTOONRow(line string) ([]string, error) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return nil, nil
	}
	if !strings.ContainsRune(trimmed, '\\') {
		r := csv.NewReader(strings.NewReader(trimmed))
		r.FieldsPerRecord = -1
		r.LazyQuotes = true
		return r.Read()
	}
	return parseBackslashRow(trimmed)
}

func parseBackslashRow(s string) ([]string, error) {
	var fields []string
	i := 0
	n := len(s)
	for i <= n {
		if i == n {
			break
		}
		if s[i] == '"' {
			start := i
			i++
			closed := false
			for i < n {
				if s[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if s[i] == '"' {
					if i+1 < n && s[i+1] == '"' {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated quoted field")
			}
			fields = append(fields, unquoteTOONValue(s[start:i]))
			if i < n && s[i] == ',' {
				i++
				if i == n {
					fields = append(fields, "")
					break
				}
			} else if i < n {
				return nil, fmt.Errorf("unexpected character %q after quoted field", s[i])
			}
		} else {
			start := i
			for i < n && s[i] != ',' {
				i++
			}
			fields = append(fields, s[start:i])
			if i < n && s[i] == ',' {
				i++
				if i == n {
					fields = append(fields, "")
					break
				}
			}
		}
	}
	return fields, nil
}

func parseLabelsValue(v string) []string {
	v = strings.TrimSpace(v)
	if v == "" || v == "[]" || v == "none" {
		return nil
	}
	v = strings.TrimPrefix(v, "[")
	v = strings.TrimSuffix(v, "]")
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		label := unquoteTOONValue(strings.TrimSpace(p))
		if label != "" {
			out = append(out, label)
		}
	}
	return out
}
