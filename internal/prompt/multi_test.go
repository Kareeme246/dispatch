package prompt

import (
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestRenderMultiDelegatesSingleIssueIdentically(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch")
	run := model.Run{
		ID:             "run-single",
		Project:        "dispatch",
		Source:         "github",
		IssueID:        "42",
		IssueTitle:     "Add dark mode toggle",
		Task:           model.TaskImplement,
		Branch:         "dispatch/42-abcd",
		DeliveryMethod: "human-review",
	}
	detail := sampleDetail()

	if got, want := RenderTaskPromptMulti(run, []*model.IssueDetail{detail}), RenderTaskPrompt(run, detail); got != want {
		t.Fatalf("RenderTaskPromptMulti differed from RenderTaskPrompt for single issue:\ngot:\n%s\nwant:\n%s", got, want)
	}
	if got, want := RenderMulti(cfg, run, []*model.IssueDetail{detail}), Render(cfg, run, detail); got != want {
		t.Fatalf("RenderMulti differed from Render for single issue:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderMultiIssuePromptAndContract(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch")
	run := model.Run{
		ID:         "run-multi",
		Project:    "dispatch",
		Source:     "linear",
		IssueID:    "OFF-19",
		IssueTitle: "Multi-issue dispatch",
		Issues: []model.RunIssue{
			{Source: "linear", ID: "OFF-19", Title: "Multi-issue dispatch", URL: "https://linear.app/off/issue/OFF-19"},
			{Source: "linear", ID: "OFF-20", Title: "Split view polish", URL: "https://linear.app/off/issue/OFF-20"},
			{Source: "github", ID: "42", Title: "CLI flags"},
		},
		Task:           model.TaskImplement,
		Branch:         "dispatch/off-19-plus-2-ab12",
		ArtifactDir:    "/tmp/dispatch/runs/run-multi/artifacts",
		Subagents:      model.SubagentsSmall,
		DeliveryMethod: "human-review",
	}

	details := []*model.IssueDetail{
		{
			Issue: model.Issue{
				Source:  "linear",
				ID:      "OFF-19",
				Title:   "Multi-issue dispatch",
				State:   "In Progress",
				Author:  "alice",
				Labels:  []string{"feature", "tui"},
				URL:     "https://linear.app/off/issue/OFF-19",
				Project: "dispatch",
			},
			Body: "Allow selecting multiple issues in TUI and CLI.",
			Comments: []model.IssueComment{
				{Author: "bob", Created: "2h ago", Body: "Preserve selection order."},
			},
		},
		{
			Issue: model.Issue{
				Source: "linear",
				ID:     "OFF-20",
				Title:  "Split view polish",
				State:  "Todo",
				URL:    "https://linear.app/off/issue/OFF-20",
			},
			Body: "Keep wizard context legible when multiple issues are selected.",
		},
	}

	sys := RenderSystemContract(cfg, run)
	for _, want := range []string{
		"- Issues: `linear:OFF-19, linear:OFF-20, github:42` (`$DISPATCH_ISSUES`)",
		"Implement all 3 listed issues cleanly together",
	} {
		if !strings.Contains(sys, want) {
			t.Fatalf("RenderSystemContract missing %q:\n%s", want, sys)
		}
	}

	task := RenderTaskPromptMulti(run, details)
	for _, want := range []string{
		"# Dispatch Task (3 Issues)",
		"## Issues Overview",
		"- Project: `dispatch`",
		"1. [`linear`] `OFF-19` - Multi-issue dispatch",
		"2. [`linear`] `OFF-20` - Split view polish",
		"3. [`github`] `#42` - CLI flags",
		"## Issue 1: OFF-19 - Multi-issue dispatch",
		"Allow selecting multiple issues in TUI and CLI.",
		"Preserve selection order.",
		"## Issue 2: OFF-20 - Split view polish",
		"Keep wizard context legible when multiple issues are selected.",
		"## Issue 3: #42 - CLI flags",
		"_No issue description provided._",
	} {
		if !strings.Contains(task, want) {
			t.Fatalf("RenderTaskPromptMulti missing %q:\n%s", want, task)
		}
	}

	combined := RenderMulti(cfg, run, details)
	if !strings.Contains(combined, "# Dispatch System Contract") || !strings.Contains(combined, "# Dispatch Task (3 Issues)") {
		t.Fatalf("RenderMulti missing contract or task section:\n%s", combined)
	}
}
