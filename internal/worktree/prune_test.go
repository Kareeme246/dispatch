package worktree

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestPrunePoolParsesDryRunAndAppliedOutputs(t *testing.T) {
	var seenArgs [][]string
	runner := &fakeRunner{
		runFn: func(_ string, name string, args ...string) ([]byte, []byte, error) {
			seenArgs = append(seenArgs, append([]string{name}, args...))
			if name == "treehouse" && strings.Contains(strings.Join(args, " "), "--yes") {
				return []byte("🌳 Pruned 2 stale worktrees across 8 pools and reclaimed 1.4 GiB.\n🌳 Skipped 3 unsafe idle worktrees:\n"), nil, nil
			}
			if name == "treehouse" {
				return []byte("🌳 Dry run: would prune 2 stale worktrees across 8 pools and reclaim 1.4 GiB.\n🌳 Skipped 3 unsafe idle worktrees:\n"), nil, nil
			}
			return nil, nil, errors.New("unexpected command " + name)
		},
	}

	mgr := NewManager(runner)

	dry := mgr.PrunePool(context.Background(), false, false)
	if !dry.Reachable || dry.Applied || dry.Candidates != 2 || dry.Skipped != 3 || dry.ReclaimLabel != "1.4 GiB" || dry.Error != "" {
		t.Fatalf("unexpected dry-run pool result: %+v", dry)
	}
	if strings.Contains(strings.Join(seenArgs[0], " "), "--yes") {
		t.Fatalf("dry-run must not pass --yes: %v", seenArgs[0])
	}

	applied := mgr.PrunePool(context.Background(), true, true)
	if !applied.Reachable || !applied.Applied || applied.Removed != 2 || applied.Skipped != 3 || applied.ReclaimLabel != "1.4 GiB" {
		t.Fatalf("unexpected applied pool result: %+v", applied)
	}
	appliedCmd := strings.Join(seenArgs[1], " ")
	if !strings.Contains(appliedCmd, "--yes") || !strings.Contains(appliedCmd, "--prune-orphans") {
		t.Fatalf("expected --yes and --prune-orphans, got %q", appliedCmd)
	}

}
