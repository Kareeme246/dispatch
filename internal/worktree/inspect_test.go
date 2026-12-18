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

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func TestInspectReportsHeadDirtyAndUnpushed(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	wt := filepath.Join(root, "wt")
	gitIn(t, root, "init", "--bare", "-q", origin)
	gitIn(t, root, "clone", "-q", origin, wt)
	if err := os.WriteFile(filepath.Join(wt, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt, "add", ".")
	gitIn(t, wt, "commit", "-qm", "first")
	gitIn(t, wt, "push", "-q", "origin", "HEAD")

	m := NewManager(execx.NewOSRunner())
	st, err := m.Inspect(context.Background(), "local", "", wt, "")
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if !st.Exists || st.Dirty || st.Unpushed != 0 || len(st.Head) != 40 || !st.SafeToReturn() {
		t.Fatalf("expected a clean pushed worktree, got %+v", st)
	}

	gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "local only")
	local := gitOut(t, wt, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(wt, "b.txt"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err = m.Inspect(context.Background(), "local", "", wt, local)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if !st.Dirty || st.Unpushed != 1 || st.SafeToReturn() || st.KeepReason() != "uncommitted changes" {
		t.Fatalf("expected dirty work with one unpushed commit, got %+v", st)
	}
	if err := os.Remove(filepath.Join(wt, "b.txt")); err != nil {
		t.Fatal(err)
	}
	st, _ = m.Inspect(context.Background(), "local", "", wt, "")
	if st.SafeToReturn() || st.KeepReason() != "1 unpushed commit(s)" {
		t.Fatalf("expected unpushed commits kept without a delivered head, got %+v", st)
	}

	gitIn(t, wt, "commit", "-q", "--allow-empty", "-m", "added later on the PR")
	prHead := gitOut(t, wt, "rev-parse", "HEAD")
	gitIn(t, wt, "reset", "-q", "--hard", local)
	st, _ = m.Inspect(context.Background(), "local", "", wt, prHead)
	if !st.Delivered || !st.SafeToReturn() {
		t.Fatalf("expected a HEAD behind the delivered PR head to be safe, got %+v", st)
	}
	st, _ = m.Inspect(context.Background(), "local", "", wt, "zz-not-a-commit")
	if st.Delivered || st.SafeToReturn() {
		t.Fatalf("expected a malformed delivered head to be ignored, got %+v", st)
	}

	gone, err := m.Inspect(context.Background(), "local", "", filepath.Join(root, "missing"), "")
	if err != nil || gone.Exists || !gone.SafeToReturn() {
		t.Fatalf("expected a missing worktree to report as gone, got %+v err=%v", gone, err)
	}
}
