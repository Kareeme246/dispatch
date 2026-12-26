package config

import (
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
)

const adversarialReviewPrompt = "When implementation is complete, commit all changes cleanly on the current feature branch and load and follow the `no-mistakes` skill to validate and deliver the branch through all required gates."

var retiredDeliveryPrompts = map[string]string{
	model.LegacyDeliveryHumanReview: "When implementation is complete, run relevant tests, commit cleanly on the current feature branch, push the branch, and use the `gh-axi` skill (`gh-axi pr create`) to open a pull request for human review without merging.",
	model.LegacyDeliveryDirectPR:    "When implementation is complete, run relevant tests, commit cleanly on the current feature branch, push the branch, and use the `gh-axi` skill (`gh-axi pr create`) to open a pull request. Do not wait for a code review. Watch the pull request's CI checks, fix and push any failures until every check passes, then merge it with the repository's allowed merge method and delete the branch. If branch protection or a required review blocks the merge, leave the pull request open and report what is blocking it.",
}

func defaultReviewHooks() []HookConfig {
	return []HookConfig{
		{
			Name:        model.ReviewAdversarial,
			Label:       "Adversarial Review (no-mistakes)",
			Description: "Commit changes on the worktree branch and run the no-mistakes validation pipeline",
			Prompt:      adversarialReviewPrompt,
		},
		{
			Name:        model.ReviewSelf,
			Label:       "Self-review",
			Description: "The agent reviews its own diff, runs tests and lint, and opens a pull request",
			Prompt:      "When implementation is complete, review your own full diff against the base branch as a strict reviewer would and fix every problem you find. Run the relevant tests and lint, commit cleanly on the current feature branch, push the branch, and use the `gh-axi` skill (`gh-axi pr create`) to open a pull request. Watch the pull request's CI checks, and fix and push any failures until every check passes.",
		},
	}
}

func upgradeDeliveryHooks(old []HookConfig) []HookConfig {
	out := make([]HookConfig, 0, len(old))
	for _, h := range old {
		prompt := strings.TrimSpace(h.Prompt)
		if retired, ok := retiredDeliveryPrompts[h.Name]; ok && (prompt == "" || prompt == retired) {
			continue
		}
		if h.Name == model.ReviewAdversarial && prompt == "" {
			h.Prompt = adversarialReviewPrompt
		}
		out = append(out, h)
	}
	return out
}

func (c *Config) mergeReviewHooks(src HooksConfig) error {
	c.Hooks.Review = mergeHooks(c.Hooks.Review, upgradeDeliveryHooks(src.LegacyDelivery))
	c.Hooks.Review = mergeHooks(c.Hooks.Review, src.Review)

	chosen := model.Delivery{Review: strings.TrimSpace(src.DefaultReview)}
	if raw := strings.TrimSpace(string(src.DefaultMerge)); raw != "" {
		policy, ok := model.ParseMergePolicy(raw)
		if !ok {
			return fmt.Errorf("%s: hooks.default_merge %q is not valid (valid: yolo, human)", c.ConfigPath(), raw)
		}
		chosen.Merge = policy
	}
	chosen = chosen.Or(c.ResolveDelivery(src.LegacyDefaultDelivery)).Or(c.DefaultDelivery())
	c.Hooks.DefaultReview, c.Hooks.DefaultMerge = chosen.Review, chosen.Merge
	return nil
}

func (c *Config) DefaultDelivery() model.Delivery {
	return model.Delivery{Review: c.Hooks.DefaultReview, Merge: c.Hooks.DefaultMerge}
}

func (c *Config) ResolveDelivery(method string) model.Delivery {
	resolved := model.ResolveDelivery(method)
	if name := strings.TrimSpace(method); name != "" {
		if _, custom := c.FindReviewHook(name); custom {
			resolved.Review = name
		}
	}
	return resolved
}

func (c *Config) RequestDelivery(req model.DispatchRequest) model.Delivery {
	asked := model.Delivery{Review: strings.TrimSpace(req.ReviewMethod), Merge: req.MergePolicy}
	return asked.Or(c.ResolveDelivery(req.DeliveryMethod)).Or(c.DefaultDelivery())
}

func (c *Config) RunDelivery(run model.Run) model.Delivery {
	stored := model.Delivery{Review: run.ReviewMethod, Merge: run.MergePolicy}
	return stored.Or(c.ResolveDelivery(run.DeliveryMethod)).Or(c.DefaultDelivery())
}

func (c *Config) FindReviewHook(name string) (HookConfig, bool) {
	for _, h := range c.Hooks.Review {
		if h.Name == name {
			return h, true
		}
	}
	return HookConfig{}, false
}
