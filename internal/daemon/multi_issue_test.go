package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
)

type stubIssueProvider struct {
	name      string
	available bool
	details   map[string]*model.IssueDetail
	errs      map[string]error
}

func (s *stubIssueProvider) Name() string                 { return s.name }
func (s *stubIssueProvider) DisplayName() string          { return s.name }
func (s *stubIssueProvider) Available() bool              { return s.available }
func (s *stubIssueProvider) StatusNote() string           { return "ok" }
func (s *stubIssueProvider) Enabled(_ model.Project) bool { return true }
func (s *stubIssueProvider) MatchesID(id string) bool {
	return strings.HasPrefix(strings.ToUpper(id), "OFF-")
}
func (s *stubIssueProvider) ValidateScope(_ context.Context, scope string) (string, error) {
	return scope, nil
}
func (s *stubIssueProvider) List(_ context.Context, _ model.Project, _ string, _ int) ([]model.Issue, error) {
	return nil, nil
}
func (s *stubIssueProvider) IssueClosed(_ context.Context, _ model.Project, _ string) (bool, error) {
	return false, nil
}
func (s *stubIssueProvider) Get(_ context.Context, _ model.Project, id string) (*model.IssueDetail, error) {
	if err := s.errs[id]; err != nil {
		return nil, err
	}
	if d, ok := s.details[id]; ok {
		return d, nil
	}
	return nil, errors.New("not found")
}

func TestDaemonMultiIssueDispatchPromptsBranchWindowAndEnv(t *testing.T) {
	var openedWindowName string
	var openedCmd []string

	_, st, _, d := setupTestEnv(t, func(_, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "resource-monitor-axi":
			return []byte(`{"local":{"host":"local","alias":"local","verdict":"free","cpuPct":10,"memPct":20}}`), nil, nil
		case "treehouse":
			if len(args) > 0 && args[0] == "lease" {
				return []byte(`{"path":"/tmp/wt-multi"}`), nil, nil
			}
			return []byte("ok"), nil, nil
		case "rex":
			if len(args) > 0 && args[0] == "ls" {
				return []byte(`{"sessions":[]}`), nil, nil
			}
			if len(args) > 0 && args[0] == "new" {
				return []byte(`{"session_id":"sess-multi"}`), nil, nil
			}
			if len(args) >= 3 && args[0] == "window" && args[1] == "new" {
				openedWindowName = args[2]
				openedCmd = append([]string(nil), args...)
				return []byte(`{"window_id":"win-multi","block_id":"blk-multi"}`), nil, nil
			}
			return []byte(`{}`), nil, nil
		case "gh-axi":
			if len(args) >= 3 && args[0] == "issue" && args[1] == "view" && args[2] == "42" {
				return []byte("issue:\n  number: 42\n  title: \"GitHub follow-up\"\n  state: OPEN\n  body: \"Wire CLI support for multiple issues.\"\n  url: https://github.com/acme/dispatch/issues/42\n"), nil, nil
			}
		}
		return []byte("{}"), nil, nil
	})

	linearStub := &stubIssueProvider{
		name:      "linear",
		available: true,
		details: map[string]*model.IssueDetail{
			"OFF-19": {
				Issue: model.Issue{
					Source: "linear",
					ID:     "OFF-19",
					Title:  "Multi-issue dispatch",
					State:  "Todo",
					URL:    "https://linear.app/off/issue/OFF-19",
				},
				Body: "Users should be able to select multiple issues during a dispatch.",
			},
		},
		errs: map[string]error{
			"OFF-20": errors.New("temporary linear timeout"),
		},
	}
	d.issues = issues.NewRegistry(
		issues.NewGitHubProvider(d.runner),
		linearStub,
	)

	ctx := context.Background()
	splitOn := true
	run, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		Issues: []model.RunIssue{
			{Source: "linear", ID: "OFF-19"},
			{Source: "linear", ID: "OFF-20", Title: "Fallback title for OFF-20"},
			{Source: "github", ID: "#42"},
			{Source: "linear", ID: "off-19"},
		},
		Task:             model.TaskImplement,
		Harness:          "claude",
		SplitReviewBlock: &splitOn,
	})
	if err != nil {
		t.Fatalf("DispatchRun multi-issue: %v", err)
	}

	if run.Source != "linear" || run.IssueID != "OFF-19" || run.IssueTitle != "Multi-issue dispatch" {
		t.Fatalf("unexpected primary fields: source=%q id=%q title=%q", run.Source, run.IssueID, run.IssueTitle)
	}
	if len(run.Issues) != 3 {
		t.Fatalf("expected 3 deduplicated issues on run, got %+v", run.Issues)
	}
	if !run.IsMultiIssue() || run.IssueBadge() != "OFF-19 +2" {
		t.Fatalf("expected multi-issue badge OFF-19 +2, got %q", run.IssueBadge())
	}

	dup, err := d.DispatchRun(ctx, model.DispatchRequest{
		Project: "dispatch",
		Issues: []model.RunIssue{
			{Source: "github", ID: "42"},
			{Source: "linear", ID: "OFF-20"},
			{Source: "linear", ID: "OFF-19"},
		},
		Task:    model.TaskImplement,
		Harness: "claude",
	})
	if err != nil {
		t.Fatalf("duplicate DispatchRun: %v", err)
	}
	if dup.ID != run.ID {
		t.Fatalf("expected same issue set to deduplicate to %s, got %s", run.ID, dup.ID)
	}

	taskPromptBytes, err := os.ReadFile(filepath.Join(run.RunDir, "task_prompt.md"))
	if err != nil {
		t.Fatalf("read task_prompt.md: %v", err)
	}
	taskPrompt := string(taskPromptBytes)
	for _, want := range []string{
		"# Dispatch Task (3 Issues)",
		"OFF-19",
		"Users should be able to select multiple issues during a dispatch.",
		"OFF-20",
		"Fallback title for OFF-20",
		"#42",
		"Wire CLI support for multiple issues.",
	} {
		if !strings.Contains(taskPrompt, want) {
			t.Fatalf("task_prompt.md missing %q:\n%s", want, taskPrompt)
		}
	}

	sysPromptBytes, err := os.ReadFile(filepath.Join(run.RunDir, "system_prompt.md"))
	if err != nil {
		t.Fatalf("read system_prompt.md: %v", err)
	}
	if !strings.Contains(string(sysPromptBytes), "OFF-19, OFF-20, #42") {
		t.Fatalf("system_prompt.md missing multi-issue summary:\n%s", string(sysPromptBytes))
	}
	if !strings.Contains(string(sysPromptBytes), "dispatch run review") {
		t.Fatalf("system_prompt.md missing split review delivery instructions:\n%s", string(sysPromptBytes))
	}

	branch := buildBranchName(run)
	if !strings.HasPrefix(branch, "dispatch/off-19-plus-2-") {
		t.Fatalf("unexpected multi-issue branch name: %q", branch)
	}
	singleRun := model.Run{Sandbox: model.RunSandbox{Provider: model.SandboxNone}, ID: run.ID, Source: "linear", IssueID: "OFF-19", Harness: "claude"}
	if got := buildBranchName(singleRun); !strings.HasPrefix(got, "dispatch/off-19-") || strings.Contains(got, "plus") {
		t.Fatalf("expected single-issue branch naming unchanged, got %q", got)
	}
	if got := buildWindowName(run); got != "OFF-19+2-"+run.ID[len(run.ID)-4:] {
		t.Fatalf("expected run-unique multi-issue window name, got %q", got)
	}
	if got := buildWindowName(singleRun); got != "off-19-claude-"+run.ID[len(run.ID)-4:] {
		t.Fatalf("expected run-unique single-issue window name, got %q", got)
	}

	proj, err := st.GetProject("dispatch")
	if err != nil {
		t.Fatalf("get project: %v", err)
	}
	env := d.buildRunDispatchEnv(run, proj, run.ArtifactDir, branch, "")
	if env["DISPATCH_ISSUES"] != "OFF-19,OFF-20,#42" {
		t.Fatalf("DISPATCH_ISSUES = %q, want OFF-19,OFF-20,#42", env["DISPATCH_ISSUES"])
	}
	if env["DISPATCH_SPLIT_REVIEW_BLOCK"] != "1" {
		t.Fatalf("DISPATCH_SPLIT_REVIEW_BLOCK = %q, want 1", env["DISPATCH_SPLIT_REVIEW_BLOCK"])
	}

	if err := d.TickScheduler(ctx); err != nil {
		t.Fatalf("TickScheduler: %v", err)
	}
	if openedWindowName != "OFF-19+2-"+run.ID[len(run.ID)-4:] {
		t.Fatalf("expected run-unique rex window name, got %q", openedWindowName)
	}
	joinedCmd := strings.Join(openedCmd, " ")
	if !strings.Contains(joinedCmd, "DISPATCH_ISSUES='OFF-19,OFF-20,#42'") {
		t.Fatalf("expected DISPATCH_ISSUES in harness launch command, got: %s", joinedCmd)
	}
}
