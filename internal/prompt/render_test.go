package prompt

import (
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func sampleDetail() *model.IssueDetail {
	return &model.IssueDetail{
		Issue: model.Issue{
			Source:  "github",
			ID:      "42",
			Title:   "Add dark mode toggle",
			State:   "open",
			Author:  "alice",
			Created: "2d ago",
			Labels:  []string{"ui", "enhancement"},
			URL:     "https://github.com/Kareeme246/dispatch/issues/42",
			Project: "dispatch",
		},
		Type: "feature",
		Body: "Users should be able to toggle dark mode.\n\nPersist preference locally.",
		Comments: []model.IssueComment{
			{
				Author:  "bob",
				Created: "1d ago",
				Body:    "Please respect prefers-color-scheme on first load.",
			},
		},
	}
}

func TestRenderDesignTask(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch")
	run := model.Run{
		ID:          "run-001",
		Project:     "dispatch",
		Source:      "github",
		IssueID:     "42",
		IssueTitle:  "Add dark mode toggle",
		Task:        model.TaskDesign,
		DesignHook:  "lavish-axi",
		Subagents:   model.SubagentsNone,
		ArtifactDir: "/tmp/dispatch/runs/run-001/artifacts",
	}

	out := Render(cfg, run, sampleDetail())
	out2 := Render(cfg, run, sampleDetail())
	if out != out2 {
		t.Fatalf("expected deterministic rendering")
	}

	checks := []string{
		"dispatch",
		"github",
		"#42",
		"Add dark mode toggle",
		"Users should be able to toggle dark mode.",
		"Please respect prefers-color-scheme on first load.",
		"lavish-axi",
		"/tmp/dispatch/runs/run-001/artifacts",
		"design-summary.md",
		"Do not spawn sub-agents; work solo directly.",
	}
	for _, want := range checks {
		if !strings.Contains(out, want) {
			t.Fatalf("expected rendered design prompt to contain %q\n---\n%s", want, out)
		}
	}
	if strings.Contains(out, "{{ARTIFACT_DIR}}") {
		t.Fatalf("expected {{ARTIFACT_DIR}} placeholder to be substituted")
	}
	if strings.Contains(out, "## Delivery") {
		t.Fatalf("did not expect Delivery section for design-only task")
	}
}

func TestRenderImplementTaskAndDeliveryHooks(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch")
	cfg.Hooks.Delivery = append(cfg.Hooks.Delivery, config.HookConfig{
		Name:   "custom-ship",
		Label:  "Custom Shipper",
		Prompt: "Run custom release script on {{BRANCH}} and archive logs in {{ARTIFACT_DIR}}.",
	})

	cases := []struct {
		name           string
		deliveryMethod string
		wantSnippet    string
	}{
		{
			name:           "adversarial default",
			deliveryMethod: "adversarial",
			wantSnippet:    "no-mistakes",
		},
		{
			name:           "human review",
			deliveryMethod: "human-review",
			wantSnippet:    "gh-axi pr create",
		},
		{
			name:           "direct pr",
			deliveryMethod: "direct-pr",
			wantSnippet:    "Do not wait for a code review",
		},
		{
			name:           "custom hook",
			deliveryMethod: "custom-ship",
			wantSnippet:    "Run custom release script on dispatch/42-dark-mode and archive logs in /tmp/artifacts.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := model.Run{
				ID:             "run-002",
				Project:        "dispatch",
				Source:         "github",
				IssueID:        "42",
				Task:           model.TaskImplement,
				Branch:         "dispatch/42-dark-mode",
				WorktreePath:   "/tmp/worktrees/dispatch-42",
				ArtifactDir:    "/tmp/artifacts",
				Subagents:      model.SubagentsSmall,
				DeliveryMethod: tc.deliveryMethod,
			}

			out := Render(cfg, run, sampleDetail())
			for _, want := range []string{
				"dispatch/42-dark-mode",
				"## Delivery",
				tc.wantSnippet,
				"You may spawn a small team of 2-5 focused sub-agents when parallelizing independent tasks helps.",
			} {
				if !strings.Contains(out, want) {
					t.Fatalf("expected output to contain %q\n---\n%s", want, out)
				}
			}
		})
	}
}

func TestRenderDesignAndImplementTask(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch")
	run := model.Run{
		ID:             "run-003",
		Project:        "dispatch",
		Source:         "github",
		IssueID:        "42",
		Task:           model.TaskDesignImplement,
		Branch:         "dispatch/42-full",
		ArtifactDir:    "/tmp/dispatch/runs/run-003/artifacts",
		Subagents:      model.SubagentsMedium,
		DeliveryMethod: "human-review",
	}

	out := Render(cfg, run, sampleDetail())
	for _, want := range []string{
		"Design Phase",
		"Implementation Phase",
		"same agent",
		"lavish-axi",
		"/tmp/dispatch/runs/run-003/artifacts",
		"design-summary.md",
		"dispatch/42-full",
		"## Delivery",
		"gh-axi pr create",
		"You may use a medium dynamic workflow of 5-10 sub-agents for parallel exploration, implementation, and verification.",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected design+implement prompt to contain %q\n---\n%s", want, out)
		}
	}
	if strings.Contains(out, "{{ARTIFACT_DIR}}") {
		t.Fatalf("expected {{ARTIFACT_DIR}} placeholder to be substituted")
	}
}

func TestRenderSubagentTiersAndCustomNote(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch")

	tiers := []struct {
		tier model.SubagentTier
		want string
	}{
		{model.SubagentsNone, "Do not spawn sub-agents; work solo directly."},
		{model.SubagentsSmall, "You may spawn a small team of 2-5 focused sub-agents when parallelizing independent tasks helps."},
		{model.SubagentsMedium, "You may use a medium dynamic workflow of 5-10 sub-agents for parallel exploration, implementation, and verification."},
		{model.SubagentsLarge, "You may scale dynamically to 10+ sub-agents for broad parallel orchestration."},
	}

	note := "Keep one sub-agent dedicated to UI tests and another to backend migrations."
	for _, tc := range tiers {
		run := model.Run{
			Project:       "dispatch",
			Source:        "github",
			IssueID:       "7",
			IssueTitle:    "Refactor pipeline",
			Task:          model.TaskImplement,
			Branch:        "dispatch/7-refactor",
			Subagents:     tc.tier,
			SubagentsNote: note,
		}
		out := Render(cfg, run, nil)
		if !strings.Contains(out, tc.want) {
			t.Fatalf("tier %s: expected %q in output\n---\n%s", tc.tier, tc.want, out)
		}
		if !strings.Contains(out, note) {
			t.Fatalf("tier %s: expected custom note verbatim in output\n---\n%s", tc.tier, out)
		}
	}
}

func TestRenderSystemContractAndTaskPromptSplit(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch")
	run := model.Run{
		ID:             "run-split",
		Project:        "dispatch",
		Source:         "github",
		IssueID:        "42",
		IssueTitle:     "Add dark mode toggle",
		Task:           model.TaskDesignImplement,
		DesignHook:     "lavish-axi",
		DeliveryMethod: "adversarial",
		Branch:         "dispatch/42-split",
		ArtifactDir:    "/tmp/dispatch/runs/run-split/artifacts",
		Subagents:      model.SubagentsSmall,
		SubagentsNote:  "Use one agent for docs",
	}
	detail := sampleDetail()

	sys := RenderSystemContract(cfg, run)
	task := RenderTaskPrompt(run, detail)
	combined := Render(cfg, run, detail)

	for _, want := range []string{
		"$DISPATCH_ARTIFACT_DIR",
		"$DISPATCH_ARTIFACT_DIR/board-url.txt",
		"design-summary.md",
		"Design Phase",
		"Implementation Phase",
		"lavish-axi",
		"no-mistakes",
		"Use one agent for docs",
	} {
		if !strings.Contains(sys, want) {
			t.Errorf("RenderSystemContract missing %q:\n%s", want, sys)
		}
	}
	if strings.Contains(sys, "Users should be able to toggle dark mode.") {
		t.Errorf("RenderSystemContract should not contain issue body")
	}

	for _, want := range []string{
		"dispatch",
		"#42",
		"Add dark mode toggle",
		"Users should be able to toggle dark mode.",
		"Please respect prefers-color-scheme on first load.",
	} {
		if !strings.Contains(task, want) {
			t.Errorf("RenderTaskPrompt missing %q:\n%s", want, task)
		}
	}
	if strings.Contains(task, "## Delivery") || strings.Contains(task, "board-url.txt") {
		t.Errorf("RenderTaskPrompt should remain clean issue-only content:\n%s", task)
	}

	wantCombined := strings.TrimSpace(sys) + "\n\n" + strings.TrimSpace(task) + "\n"
	if combined != wantCombined {
		t.Errorf("Render should combine RenderSystemContract + RenderTaskPrompt")
	}
}

func TestRenderCompletionAndAutoCloseSection(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/dispatch")

	for _, method := range []string{"adversarial", "direct-pr"} {
		run := model.Run{
			ID:             "run-auto",
			Project:        "dispatch",
			Source:         "github",
			IssueID:        "15",
			Task:           model.TaskImplement,
			Branch:         "dispatch/15-abcd",
			DeliveryMethod: method,
		}
		out := RenderSystemContract(cfg, run)
		for _, want := range []string{
			"$DISPATCH_FINISH_SCRIPT",
			"## Completion & Auto-Close",
			"dispatch run finish --wait",
			`sh "$DISPATCH_FINISH_SCRIPT" --wait`,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("method %s: missing %q in contract:\n%s", method, want, out)
			}
		}
	}

	for _, method := range []string{"human-review", "no-mistakes", "my-custom-hook"} {
		humanRun := model.Run{
			ID:             "run-human",
			Project:        "dispatch",
			Source:         "github",
			IssueID:        "15",
			Task:           model.TaskImplement,
			Branch:         "dispatch/15-efgh",
			DeliveryMethod: method,
		}
		humanOut := RenderSystemContract(cfg, humanRun)
		if !strings.Contains(humanOut, "## Completion & Auto-Close") || !strings.Contains(humanOut, "do not call `dispatch run finish`") {
			t.Errorf("method %s: expected leave-open completion guidance, got:\n%s", method, humanOut)
		}
		if strings.Contains(humanOut, "After opening and merging your pull request") {
			t.Errorf("method %s: must not be told to merge its own PR:\n%s", method, humanOut)
		}
	}
}

func TestRenderSplitReviewBlockDelivery(t *testing.T) {
	baseRun := model.Run{
		ID:             "run-split-rev",
		Project:        "dispatch",
		Source:         "linear",
		IssueID:        "OFF-20",
		Task:           model.TaskImplement,
		Branch:         "dispatch/off-20-abcd",
		DeliveryMethod: "adversarial",
	}

	disabledCfg := config.DefaultConfig("/tmp/dispatch")
	disabledOut := RenderSystemContract(disabledCfg, baseRun)
	if strings.Contains(disabledOut, "dispatch run review") || strings.Contains(disabledOut, "rex split") {
		t.Fatalf("expected default adversarial prompt without split review instructions:\n%s", disabledOut)
	}
	if !strings.Contains(disabledOut, "load and follow the `no-mistakes` skill") {
		t.Fatalf("expected original adversarial prompt preserved when disabled:\n%s", disabledOut)
	}

	cfgEnabled := config.DefaultConfig("/tmp/dispatch")
	cfgEnabled.Hooks.SplitReviewBlock = true
	for name, out := range map[string]string{
		"via config": RenderSystemContract(cfgEnabled, baseRun),
		"via run": func() string {
			r := baseRun
			r.SplitReviewBlock = true
			return RenderSystemContract(disabledCfg, r)
		}(),
	} {
		for _, want := range []string{
			"split-screen Rex block",
			"dispatch run review",
			`rex split -b "$REX_BLOCK" --split=right --keep-open --label review --focus=false`,
			"no-mistakes",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s: expected %q in rendered contract:\n%s", name, want, out)
			}
		}
		if strings.Contains(out, "load and follow the `no-mistakes` skill") {
			t.Fatalf("%s: should replace inline skill instructions with split-screen instructions:\n%s", name, out)
		}
	}

	humanRun := baseRun
	humanRun.DeliveryMethod = "human-review"
	humanRun.SplitReviewBlock = true
	humanOut := RenderSystemContract(cfgEnabled, humanRun)
	if strings.Contains(humanOut, "dispatch run review") || !strings.Contains(humanOut, "gh-axi pr create") {
		t.Fatalf("non-adversarial delivery must stay unchanged even when split review is enabled:\n%s", humanOut)
	}
}
