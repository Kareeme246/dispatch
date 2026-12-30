package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func deliveryProject(t *testing.T) (string, *fakeRunner) {
	t.Helper()
	baseDir := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "demo-app")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner()
	if code, out, _ := runCLI(t, baseDir, runner, nil, "project", "add", repoDir); code != 0 {
		t.Fatalf("project add failed (%d): %s", code, out)
	}
	return baseDir, runner
}

func TestRunStartReviewAndMergeFlags(t *testing.T) {
	cases := map[string]struct {
		flags  []string
		want   model.Delivery
		legacy string
	}{
		"defaults":     {nil, model.Delivery{Review: "adversarial", Merge: "yolo"}, "adversarial"},
		"both":         {[]string{"--review", "adversarial", "--merge", "human"}, model.Delivery{Review: "adversarial", Merge: "human"}, "human-review"},
		"merge only":   {[]string{"--merge", "human"}, model.Delivery{Review: "adversarial", Merge: "human"}, "human-review"},
		"review only":  {[]string{"--review", "self"}, model.Delivery{Review: "self", Merge: "yolo"}, "direct-pr"},
		"old human":    {[]string{"--delivery", "human-review"}, model.Delivery{Review: "self", Merge: "human"}, "human-review"},
		"old directpr": {[]string{"--delivery", "direct-pr"}, model.Delivery{Review: "self", Merge: "yolo"}, "direct-pr"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			baseDir, runner := deliveryProject(t)
			args := append([]string{"run", "start", "--project", "demo-app", "--issue", "github:7", "--harness", "claude", "--no-daemon", "--json"}, tc.flags...)
			code, out, _ := runCLI(t, baseDir, runner, nil, args...)
			var run model.Run
			if code != 0 || json.Unmarshal([]byte(out), &run) != nil {
				t.Fatalf("run start failed (%d): %s", code, out)
			}
			if run.Delivery() != tc.want || run.DeliveryMethod != tc.legacy {
				t.Fatalf("got %+v legacy=%q", run.Delivery(), run.DeliveryMethod)
			}
			_, out, _ = runCLI(t, baseDir, runner, nil, "run", "inspect", run.ID)
			if !strings.Contains(out, "review: "+tc.want.Review) || !strings.Contains(out, "merge: "+string(tc.want.Merge)) {
				t.Fatalf("inspect misses review and merge:\n%s", out)
			}
		})
	}
}

func TestRunStartRejectsBadDeliveryFlags(t *testing.T) {
	baseDir, runner := deliveryProject(t)
	for want, flags := range map[string][]string{
		"cannot be combined":         {"--delivery", "direct-pr", "--merge", "human"},
		"invalid --review":           {"--review", "nope"},
		"invalid --merge":            {"--merge", "auto"},
		"invalid --delivery":         {"--delivery", "self"},
		"need a task that implement": {"--task", "design", "--merge", "human"},
	} {
		args := append([]string{"run", "start", "--project", "demo-app", "--issue", "github:7", "--harness", "claude", "--no-daemon"}, flags...)
		if code, out, _ := runCLI(t, baseDir, runner, nil, args...); code != 2 || !strings.Contains(out, want) {
			t.Errorf("%v: code=%d, want %q in:\n%s", flags, code, want, out)
		}
	}
}

func TestConfigSetReviewAndMergeDefaults(t *testing.T) {
	baseDir, runner := deliveryProject(t)
	for _, set := range [][2]string{{"hooks.default_delivery", "human-review"}, {"hooks.default_review", "adversarial"}, {"hooks.default_merge", "human"}} {
		if code, out, _ := runCLI(t, baseDir, runner, nil, "config", "set", set[0], set[1]); code != 0 {
			t.Fatalf("set %v (%d): %s", set, code, out)
		}
	}
	_, out, _ := runCLI(t, baseDir, runner, nil, "config", "show")
	if !strings.Contains(out, "hooks.default_review: adversarial") || !strings.Contains(out, "hooks.default_merge: human") {
		t.Fatalf("config show:\n%s", out)
	}
	if code, _, _ := runCLI(t, baseDir, runner, nil, "config", "set", "hooks.default_merge", "auto"); code != 2 {
		t.Fatalf("expected a usage error, got %d", code)
	}
}

func TestRunReleaseNeedsAKnownPR(t *testing.T) {
	baseDir, id := seedActionRun(t, model.RunIdle)
	code, out, _ := runCLI(t, baseDir, newFakeRunner(), nil, "run", "release", id)
	if code != 1 || !strings.Contains(out, "could not check the pull request") {
		t.Fatalf("code=%d\n%s", code, out)
	}
}
