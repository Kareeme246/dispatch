package prompt

import (
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func splitReviewEnabled(cfg *config.Config, run model.Run) bool {
	if run.SplitReviewBlock {
		return true
	}
	return cfg != nil && cfg.Hooks.SplitReviewBlock
}

func renderDeliverySection(b *strings.Builder, cfg *config.Config, run model.Run, artifactDir string) {
	chosen := cfg.RunDelivery(run)
	renderReviewStep(b, cfg, run, chosen.Review, artifactDir)
	b.WriteString("\n")
	renderMergeStep(b, chosen.Merge)
}

func renderReviewStep(b *strings.Builder, cfg *config.Config, run model.Run, review, artifactDir string) {
	hook, ok := cfg.FindReviewHook(review)
	if !ok {
		fmt.Fprintf(b, "Review the completed implementation on branch `%s` using review method `%s`, then open a pull request.\n", run.Branch, review)
		return
	}
	label := firstNonEmpty(hook.Label, hook.Name)
	if hook.Name == model.ReviewAdversarial && splitReviewEnabled(cfg, run) {
		fmt.Fprintf(b, "Review (`%s` - %s, split-screen Rex block):\n\n", hook.Name, label)
		b.WriteString("When implementation is complete, commit all changes cleanly on the current feature branch.\n")
		b.WriteString("Instead of running `no-mistakes` inline in this terminal, launch the review pipeline in a split-screen Rex block on the right so anyone inspecting this tab can watch the review live side-by-side:\n\n")
		b.WriteString("- Preferred: run `dispatch run review --intent \"<concise summary of what was implemented>\"` (add `--yes` to auto-resolve eligible gates, or omit `--intent` to launch the interactive `no-mistakes` CLI in the split block).\n")
		b.WriteString("- Fallback if `dispatch` is not on `PATH`: run `rex split -b \"$REX_BLOCK\" --split=right --keep-open --label review --focus=false -- no-mistakes axi run --intent \"<concise summary>\"` (or `-- no-mistakes` for the interactive CLI).\n")
		b.WriteString("- Monitor the review pipeline, address any findings or questions on the same branch, and keep the split block visible until delivery completes.\n")
		return
	}
	fmt.Fprintf(b, "Review (`%s` - %s):\n\n", hook.Name, label)
	b.WriteString(strings.TrimSpace(substitutePlaceholders(hook.Prompt, artifactDir, run.Branch)))
	b.WriteString("\n")
}

func renderMergeStep(b *strings.Builder, policy model.MergePolicy) {
	fmt.Fprintf(b, "Merge (`%s` - %s):\n\n", policy, policy.Label())
	if policy == model.MergeYolo {
		b.WriteString("You are allowed to merge this pull request yourself. Once the review above and every CI check pass, merge it with the repository's allowed merge method and delete the branch. If branch protection or a required review blocks the merge, leave the pull request open and report what is blocking it.\n")
		return
	}
	b.WriteString("Never merge this pull request yourself, even if the review step above or a skill it uses says to. Get it open with every CI check passing, then stop and leave the merge to a human. Stay in this session to answer review comments: push fixes to the same branch and keep CI green.\n")
}

func renderCompletionSection(b *strings.Builder, cfg *config.Config, run model.Run) {
	if cfg.RunDelivery(run).Merge != model.MergeYolo {
		b.WriteString("Leave the pull request open for human review and do not call `dispatch run finish` or `$DISPATCH_FINISH_SCRIPT`. Dispatch will close this session automatically once a human merges the PR.\n")
		return
	}
	b.WriteString("After opening and merging your pull request, run `dispatch run finish --wait` (or `sh \"$DISPATCH_FINISH_SCRIPT\" --wait` if `dispatch` is not on `PATH`).\n")
	b.WriteString("This deterministically verifies worktree cleanliness, CI check status, and GitHub merge state, then closes this session cleanly once the change is landed.\n")
	b.WriteString("If it exits non-zero, fix any failing CI checks, uncommitted changes, or merge blockers and re-run it - or report clearly what is blocking the merge.\n")
}
