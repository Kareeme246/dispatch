package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	PROpen   = "open"
	PRMerged = "merged"
	PRClosed = "closed"
)

var ErrUnsupported = errors.New("delivery tracking is not supported for this run")

type State struct {
	PRNumber    int
	PRURL       string
	PRState     string
	PRHeadOID   string
	IssueClosed bool
}

func (s State) Delivered() bool {
	if s.PRState == PRMerged {
		return true
	}
	return s.IssueClosed && s.PRState != PROpen
}

func (s State) Summary() string {
	switch {
	case s.PRState == PRMerged:
		return fmt.Sprintf("PR #%d merged", s.PRNumber)
	case s.Delivered():
		return "issue closed"
	case s.PRState == PROpen:
		return fmt.Sprintf("PR #%d open", s.PRNumber)
	case s.PRState == PRClosed:
		return fmt.Sprintf("PR #%d closed without merging", s.PRNumber)
	default:
		return ""
	}
}

type IssueTracker interface {
	IssueClosed(ctx context.Context, project model.Project, id string) (bool, error)
}

type Checker struct {
	runner   execx.Runner
	binary   string
	trackers map[string]IssueTracker
	reported bool
}

func NewReportedChecker(runner execx.Runner) *Checker {
	checker := NewChecker(runner)
	checker.reported = true
	return checker
}

func NewChecker(runner execx.Runner) *Checker {
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	return &Checker{runner: runner, binary: "gh", trackers: make(map[string]IssueTracker)}
}

func (c *Checker) Track(source string, tracker IssueTracker) {
	if tracker != nil {
		c.trackers[normalizeSource(source)] = tracker
	}
}

func (c *Checker) Check(ctx context.Context, project model.Project, run model.Run) (State, error) {
	repo := RepoArg(project)
	allIssues := run.AllIssues()
	hasTracker := false
	for _, it := range allIssues {
		if c.hasIssueTracker(normalizeSource(it.Source), repo) {
			hasTracker = true
			break
		}
	}
	if !hasTracker && len(allIssues) == 0 {
		hasTracker = c.hasIssueTracker(normalizeSource(run.Source), repo)
	}
	if repo == "" && !hasTracker {
		return State{}, ErrUnsupported
	}
	var st State
	if branch := strings.TrimSpace(run.Branch); branch != "" && repo != "" {
		pr, err := c.FindPR(ctx, repo, branch)
		if err != nil {
			return State{}, err
		}
		st = pr
	}
	if st.PRState == PRMerged || len(allIssues) == 0 {
		return st, nil
	}
	tracked := 0
	allClosed := true
	for _, it := range allIssues {
		issueID := model.NormalizeIssueID(it.ID)
		if issueID == "" {
			continue
		}
		closed, trackable, err := c.checkIssueClosed(ctx, normalizeSource(it.Source), project, repo, issueID)
		if c.reported && normalizeSource(it.Source) != model.SourceGitHub {
			closed, trackable = slices.Contains(run.ObservedClosed, it.Key()), true
		}
		if err != nil {
			return st, err
		}
		if !trackable {
			continue
		}
		tracked++
		if !closed {
			allClosed = false
			break
		}
	}
	if tracked > 0 && allClosed {
		st.IssueClosed = true
	}
	return st, nil
}

func (c *Checker) ClosedElsewhere(ctx context.Context, project model.Project, run model.Run) ([]string, error) {
	closed := []string{}
	for _, it := range run.AllIssues() {
		source, id := normalizeSource(it.Source), model.NormalizeIssueID(it.ID)
		if source == model.SourceGitHub || id == "" {
			continue
		}
		done, _, err := c.checkIssueClosed(ctx, source, project, "", id)
		if err != nil {
			return nil, err
		}
		if done {
			closed = append(closed, it.Key())
		}
	}
	return closed, nil
}

func (c *Checker) hasIssueTracker(source string, repo string) bool {
	if source == model.SourceGitHub {
		return repo != ""
	}
	_, ok := c.trackers[source]
	return ok || c.reported
}

func (c *Checker) checkIssueClosed(ctx context.Context, source string, project model.Project, repo string, id string) (bool, bool, error) {
	if source == model.SourceGitHub {
		if repo == "" || !isIssueNumber(id) {
			return false, false, nil
		}
		closed, err := c.issueClosed(ctx, repo, id)
		return closed, true, err
	}
	tracker, ok := c.trackers[source]
	if !ok {
		return false, false, nil
	}
	closed, err := tracker.IssueClosed(ctx, project, id)
	if errors.Is(err, issues.ErrUnsupported) {
		return false, false, nil
	}
	if err != nil {
		return false, true, err
	}
	return closed, true, nil
}

func normalizeSource(source string) string {
	source = strings.ToLower(strings.TrimSpace(source))
	if source == "" {
		return model.SourceGitHub
	}
	return source
}

type prRecord struct {
	Number     int    `json:"number"`
	URL        string `json:"url"`
	State      string `json:"state"`
	HeadRefOid string `json:"headRefOid"`
}

func (c *Checker) FindPR(ctx context.Context, repo, branch string) (State, error) {
	out, err := c.gh(ctx, withRepo([]string{"pr", "list"}, repo, "--head", branch, "--state", "all", "--limit", "10",
		"--json", "number,url,state,headRefOid")...)
	if err != nil {
		return State{}, err
	}
	var prs []prRecord
	if err := json.Unmarshal(out, &prs); err != nil {
		return State{}, fmt.Errorf("parse gh pr list: %w", err)
	}
	return pickPR(prs), nil
}

func pickPR(prs []prRecord) State {
	rank := map[string]int{PRMerged: 3, PROpen: 2, PRClosed: 1}
	var best State
	for _, pr := range prs {
		state := strings.ToLower(strings.TrimSpace(pr.State))
		if rank[state] < rank[best.PRState] || (rank[state] == rank[best.PRState] && pr.Number < best.PRNumber) {
			continue
		}
		best = State{PRNumber: pr.Number, PRURL: pr.URL, PRState: state, PRHeadOID: pr.HeadRefOid}
	}
	return best
}

func (c *Checker) issueClosed(ctx context.Context, repo, issueID string) (bool, error) {
	out, err := c.gh(ctx, "issue", "view", issueID, "-R", repo, "--json", "state")
	if err != nil {
		return false, err
	}
	var issue struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(out, &issue); err != nil {
		return false, fmt.Errorf("parse gh issue view: %w", err)
	}
	return strings.EqualFold(issue.State, "closed"), nil
}

func (c *Checker) gh(ctx context.Context, args ...string) ([]byte, error) {
	stdout, stderr, err := c.runner.Run(ctx, "", c.binary, args...)
	if err != nil {
		if msg := strings.TrimSpace(string(stderr)); msg != "" {
			return nil, fmt.Errorf("gh %s: %s: %w", args[0], msg, err)
		}
		return nil, fmt.Errorf("gh %s: %w", args[0], err)
	}
	return stdout, nil
}

func isIssueNumber(id string) bool {
	n, err := strconv.Atoi(id)
	return err == nil && n > 0
}

func RepoArg(project model.Project) string {
	owner, repo := strings.TrimSpace(project.Owner), strings.TrimSpace(project.Repo)
	if owner == "" || repo == "" {
		return ""
	}
	host := strings.TrimSpace(project.GitHost)
	if host == "" || strings.EqualFold(host, "github.com") {
		return owner + "/" + repo
	}
	return host + "/" + owner + "/" + repo
}

func withRepo(head []string, repo string, rest ...string) []string {
	if repo != "" {
		head = append(head, "-R", repo)
	}
	return append(head, rest...)
}
