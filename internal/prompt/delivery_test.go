package prompt

import (
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestRenderEveryReviewAndMergePair(t *testing.T) {
	const (
		noMistakes = "load and follow the `no-mistakes` skill"
		selfReview = "review your own full diff"
		mayMerge   = "You are allowed to merge this pull request yourself"
		neverMerge = "Never merge this pull request yourself"
		finish     = "run `dispatch run finish --wait`"
		leaveOpen  = "Leave the pull request open for human review"
	)
	all := []string{noMistakes, selfReview, mayMerge, neverMerge, finish, leaveOpen}
	cases := []struct {
		review string
		merge  model.MergePolicy
		want   []string
	}{
		{model.ReviewAdversarial, model.MergeYolo, []string{noMistakes, mayMerge, finish}},
		{model.ReviewAdversarial, model.MergeHuman, []string{noMistakes, neverMerge, leaveOpen}},
		{model.ReviewSelf, model.MergeYolo, []string{selfReview, mayMerge, finish}},
		{model.ReviewSelf, model.MergeHuman, []string{selfReview, neverMerge, leaveOpen}},
	}
	for _, tc := range cases {
		out := RenderSystemContract(config.DefaultConfig(t.TempDir()), model.Run{
			ID: "run-1", Task: model.TaskImplement, Branch: "dispatch/1", ReviewMethod: tc.review, MergePolicy: tc.merge,
		})
		for _, snippet := range all {
			want := false
			for _, w := range tc.want {
				want = want || w == snippet
			}
			if strings.Contains(out, snippet) != want {
				t.Errorf("%s + %s: contains %q = %v, want %v\n%s", tc.review, tc.merge, snippet, !want, want, out)
			}
		}
	}
}
