package cli

import (
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/spf13/cobra"
)

type deliveryFlags struct {
	review string
	merge  string
	legacy string
}

func (f *deliveryFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.review, "review", "", "How the change is reviewed (adversarial|self or a custom hooks.review name, default=hooks.default_review)")
	cmd.Flags().StringVar(&f.merge, "merge", "", "Who merges the pull request (yolo: the agent, once review and CI pass|human: it stays open for you, default=hooks.default_merge)")
	cmd.Flags().StringVar(&f.legacy, "delivery", "", "Deprecated alias for --review and --merge (adversarial|human-review|direct-pr)")
	_ = cmd.Flags().MarkHidden("delivery")
}

func (a *app) resolveStartDelivery(f deliveryFlags, task model.TaskType, base string) (model.Delivery, string, error) {
	review, merge, legacy := strings.TrimSpace(f.review), strings.TrimSpace(f.merge), strings.TrimSpace(f.legacy)
	none := model.Delivery{}
	if legacy != "" && (review != "" || merge != "") {
		return none, "", usageError("--delivery cannot be combined with --review or --merge",
			fmt.Sprintf("Run '%s --review self --merge human'", base))
	}
	if !task.Delivers() {
		if review != "" || merge != "" {
			return none, "", usageError(fmt.Sprintf("--review and --merge need a task that implements something, not %q", task),
				fmt.Sprintf("Run '%s --task design+implement --review adversarial --merge human'", base))
		}
		if _, isDesign := a.cfg.FindDesignHook(legacy); isDesign || legacy == "" {
			return none, legacy, nil
		}
	}
	if legacy != "" && !containsString(a.legacyDeliveryNames(), legacy) {
		return none, "", usageError(
			fmt.Sprintf("invalid --delivery %q (valid: %s)", legacy, strings.Join(a.legacyDeliveryNames(), ", ")),
			fmt.Sprintf("Run '%s --review adversarial --merge human'", base))
	}
	if !task.Delivers() {
		return none, legacy, nil
	}
	if review != "" {
		if _, ok := a.cfg.FindReviewHook(review); !ok {
			return none, "", usageError(
				fmt.Sprintf("invalid --review %q (valid: %s)", review, strings.Join(a.reviewHookNames(), ", ")),
				fmt.Sprintf("Run '%s --review %s'", base, a.cfg.Hooks.DefaultReview))
		}
	}
	policy := model.MergePolicy("")
	if merge != "" {
		parsed, ok := model.ParseMergePolicy(merge)
		if !ok {
			return none, "", usageError(fmt.Sprintf("invalid --merge %q (valid: yolo, human)", merge),
				fmt.Sprintf("Run '%s --merge human'", base))
		}
		policy = parsed
	}
	chosen := a.cfg.RequestDelivery(model.DispatchRequest{ReviewMethod: review, MergePolicy: policy, DeliveryMethod: legacy})
	return chosen, chosen.LegacyMethod(), nil
}

func (a *app) reviewHookNames() []string {
	out := make([]string, 0, len(a.cfg.Hooks.Review))
	for _, h := range a.cfg.Hooks.Review {
		out = append(out, h.Name)
	}
	return out
}

func (a *app) legacyDeliveryNames() []string {
	out := []string{model.ReviewAdversarial, model.LegacyDeliveryHumanReview, model.LegacyDeliveryDirectPR}
	for _, name := range a.reviewHookNames() {
		if name != model.ReviewSelf && !containsString(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func (a *app) setDefaultDelivery(key, val string) error {
	const hint = "Run 'dispatch config show' to inspect current settings"
	switch key {
	case "hooks.default_review":
		if _, ok := a.cfg.FindReviewHook(val); !ok {
			return usageError(fmt.Sprintf("invalid review hook %q (valid: %s)", val, strings.Join(a.reviewHookNames(), ", ")), hint)
		}
		a.cfg.Hooks.DefaultReview = val
	case "hooks.default_merge":
		policy, ok := model.ParseMergePolicy(val)
		if !ok {
			return usageError(fmt.Sprintf("invalid merge policy %q (valid: yolo, human)", val), hint)
		}
		a.cfg.Hooks.DefaultMerge = policy
	default:
		if !containsString(a.legacyDeliveryNames(), val) {
			return usageError(fmt.Sprintf("invalid delivery hook %q (valid: %s)", val, strings.Join(a.legacyDeliveryNames(), ", ")), hint)
		}
		chosen := a.cfg.ResolveDelivery(val)
		a.cfg.Hooks.DefaultReview, a.cfg.Hooks.DefaultMerge = chosen.Review, chosen.Merge
	}
	return nil
}
