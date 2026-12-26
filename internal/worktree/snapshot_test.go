package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/execx"
)

func runGitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=tester",
		"GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=tester",
		"GIT_COMMITTER_EMAIL=tester@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestSavedBranchNameNormalizesPrefixAndChars(t *testing.T) {
	if got := SavedBranchName("dispatch/off-24-1658", "run-1"); got != "dispatch/saved/off-24-1658" {
		t.Fatalf("unexpected saved branch name: %q", got)
	}
	if got := SavedBranchName("dispatch/saved/feat/foo", "run-1"); got != "dispatch/saved/feat/foo" {
		t.Fatalf("expected no double prefix, got %q", got)
	}
	if got := SavedBranchName("", "20261223-abc"); got != "dispatch/saved/20261223-abc" {
		t.Fatalf("expected fallback to runID, got %q", got)
	}
}

func TestSnapshotBranchPreservesDirtyAndUntrackedProgressAfterWorktreeRemoved(t *testing.T) {
	root := t.TempDir()
	mainRepo := filepath.Join(root, "repo")
	wtPath := filepath.Join(root, "wt-slot")
	if err := os.MkdirAll(mainRepo, 0o755); err != nil {
		t.Fatal(err)
	}

	runGitTest(t, mainRepo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(mainRepo, ".gitignore"), []byte("ignored.tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainRepo, "app.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, mainRepo, "add", "-A")
	runGitTest(t, mainRepo, "commit", "-m", "initial")

	runGitTest(t, mainRepo, "worktree", "add", "-b", "dispatch/off-24-abcd", wtPath, "main")

	if err := os.WriteFile(filepath.Join(wtPath, "app.txt"), []byte("v2-wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtPath, "new_feature.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtPath, "ignored.tmp"), []byte("skip-me\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(execx.NewOSRunner())
	snap, err := mgr.SnapshotBranch(
		context.Background(),
		"local",
		"",
		wtPath,
		SavedBranchName("dispatch/off-24-abcd", "run-1"),
		"dispatch: saved snapshot",
	)
	if err != nil {
		t.Fatalf("SnapshotBranch dirty: %v", err)
	}
	if !snap.Existed || !snap.Dirty || snap.Branch != "dispatch/saved/off-24-abcd" || snap.Commit == "" {
		t.Fatalf("unexpected dirty snapshot result: %+v", snap)
	}

	if status := runGitTest(t, wtPath, "status", "--porcelain"); !strings.Contains(status, "app.txt") || !strings.Contains(status, "new_feature.go") {
		t.Fatalf("SnapshotBranch must not mutate worktree index/files, got status:\n%s", status)
	}

	snap2, err := mgr.SnapshotBranch(
		context.Background(),
		"local",
		"",
		wtPath,
		SavedBranchName("dispatch/off-24-abcd", "run-1"),
		"dispatch: second snapshot",
	)
	if err != nil {
		t.Fatalf("second SnapshotBranch collision: %v", err)
	}
	if snap2.Branch == snap.Branch || !strings.HasPrefix(snap2.Branch, "dispatch/saved/off-24-abcd-") {
		t.Fatalf("expected collision-safe branch suffix, got %q vs %q", snap2.Branch, snap.Branch)
	}

	runGitTest(t, mainRepo, "worktree", "remove", "--force", wtPath)
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree directory deleted, stat err=%v", err)
	}

	if got := runGitTest(t, mainRepo, "show", snap.Branch+":app.txt"); got != "v2-wip" {
		t.Fatalf("expected modified file preserved in saved branch after worktree deletion, got %q", got)
	}
	if got := runGitTest(t, mainRepo, "show", snap.Branch+":new_feature.go"); got != "package main" {
		t.Fatalf("expected untracked file preserved in saved branch after worktree deletion, got %q", got)
	}
	if files := runGitTest(t, mainRepo, "ls-tree", "-r", "--name-only", snap.Branch); strings.Contains(files, "ignored.tmp") {
		t.Fatalf("gitignored file should not be committed into snapshot branch: %s", files)
	}
}

func TestSnapshotBranchCleanUnpushedPointsDirectlyToHead(t *testing.T) {
	root := t.TempDir()
	mainRepo := filepath.Join(root, "repo")
	wtPath := filepath.Join(root, "wt-clean")
	if err := os.MkdirAll(mainRepo, 0o755); err != nil {
		t.Fatal(err)
	}

	runGitTest(t, mainRepo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(mainRepo, "a.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, mainRepo, "add", "-A")
	runGitTest(t, mainRepo, "commit", "-m", "base")

	runGitTest(t, mainRepo, "worktree", "add", "-b", "dispatch/off-99-1234", wtPath, "main")
	if err := os.WriteFile(filepath.Join(wtPath, "a.txt"), []byte("committed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, wtPath, "add", "-A")
	runGitTest(t, wtPath, "commit", "-m", "unpushed commit")
	headOID := runGitTest(t, wtPath, "rev-parse", "HEAD")

	mgr := NewManager(execx.NewOSRunner())
	snap, err := mgr.SnapshotBranch(context.Background(), "local", "", wtPath, SavedBranchName("dispatch/off-99-1234", "run-2"), "")
	if err != nil {
		t.Fatalf("SnapshotBranch clean: %v", err)
	}
	if !snap.Existed || snap.Dirty || snap.Commit != headOID || snap.Branch != "dispatch/saved/off-99-1234" {
		t.Fatalf("expected clean snapshot pointing directly at HEAD %s, got %+v", headOID, snap)
	}
}
