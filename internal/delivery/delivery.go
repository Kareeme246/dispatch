package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Kareeme246/dispatch/internal/execx"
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

type Checker struct {
	runner execx.Runner
	binary string
}

func NewChecker(runner execx.Runner) *Checker {
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	return &Checker{runner: runner, binary: "gh"}
}

func (c *Checker) Check(ctx context.Context, project model.Project, run model.Run) (State, error) {
	if !strings.EqualFold(strings.TrimSpace(run.Source), "github") && strings.TrimSpace(run.Source) != "" {
		return State{}, ErrUnsupported
	}
	repo := repoArg(project)
	if repo == "" {
		return State{}, ErrUnsupported
	}
	var st State
	if branch := strings.TrimSpace(run.Branch); branch != "" {
		pr, err := c.pullRequest(ctx, repo, branch)
		if err != nil {
			return State{}, err
		}
		st = pr
	}
	if st.PRState == PRMerged {
		return st, nil
	}
	issueID := strings.TrimPrefix(strings.TrimSpace(run.IssueID), "#")
	if !isIssueNumber(issueID) {
		return st, nil
	}
	closed, err := c.issueClosed(ctx, repo, issueID)
	if err != nil {
		return State{}, err
	}
	st.IssueClosed = closed
	return st, nil
}

type prRecord struct {
	Number     int    `json:"number"`
	URL        string `json:"url"`
	State      string `json:"state"`
	HeadRefOid string `json:"headRefOid"`
}

func (c *Checker) pullRequest(ctx context.Context, repo, branch string) (State, error) {
	out, err := c.gh(ctx, "pr", "list", "-R", repo, "--head", branch, "--state", "all", "--limit", "10",
		"--json", "number,url,state,headRefOid")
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

func repoArg(project model.Project) string {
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
