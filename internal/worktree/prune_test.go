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
			return nil, []byte("ssh: connect to host pro16: Connection timed out"), errors.New("exit status 255")
		},
	}

	mgr := NewManager(runner)

	dry := mgr.PrunePool(context.Background(), "local", "", false, false)
	if !dry.Reachable || dry.Applied || dry.Candidates != 2 || dry.Skipped != 3 || dry.ReclaimLabel != "1.4 GiB" || dry.Error != "" {
		t.Fatalf("unexpected dry-run pool result: %+v", dry)
	}
	if strings.Contains(strings.Join(seenArgs[0], " "), "--yes") {
		t.Fatalf("dry-run must not pass --yes: %v", seenArgs[0])
	}

	applied := mgr.PrunePool(context.Background(), "local", "", true, true)
	if !applied.Reachable || !applied.Applied || applied.Removed != 2 || applied.Skipped != 3 || applied.ReclaimLabel != "1.4 GiB" {
		t.Fatalf("unexpected applied pool result: %+v", applied)
	}
	appliedCmd := strings.Join(seenArgs[1], " ")
	if !strings.Contains(appliedCmd, "--yes") || !strings.Contains(appliedCmd, "--prune-orphans") {
		t.Fatalf("expected --yes and --prune-orphans, got %q", appliedCmd)
	}

	offline := mgr.PrunePool(context.Background(), "pro16", "pro16", true, false)
	if offline.Reachable || offline.Error == "" {
		t.Fatalf("expected unreachable remote error, got %+v", offline)
	}
}

func TestRemoveRemoteRunDirsValidatesPathsAndBatches(t *testing.T) {
	var commands []string
	runner := &fakeRunner{
		runFn: func(_ string, name string, args ...string) ([]byte, []byte, error) {
			commands = append(commands, name+" "+strings.Join(args, " "))
			return nil, nil, nil
		},
	}
	mgr := NewManager(runner)

	err := mgr.RemoveRemoteRunDirs(context.Background(), "pro16", []string{
		"dispatch/20261223-run1",
		"../etc/passwd",
		"dispatch/bad;rm -rf /",
		"dispatch/20261223-run2",
	})
	if err != nil {
		t.Fatalf("RemoveRemoteRunDirs: %v", err)
	}
	if len(commands) != 1 {
		t.Fatalf("expected single batched ssh command, got %d: %v", len(commands), commands)
	}
	cmd := commands[0]
	if !strings.Contains(cmd, "dispatch/20261223-run1") || !strings.Contains(cmd, "dispatch/20261223-run2") {
		t.Fatalf("expected valid paths in remote rm command, got %q", cmd)
	}
	if strings.Contains(cmd, "passwd") || strings.Contains(cmd, "bad;") {
		t.Fatalf("unsafe paths must never be sent to remote rm: %q", cmd)
	}
}
