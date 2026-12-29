package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestEnsureRepoClonesAMissingRepoIntoHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	origin := filepath.Join(t.TempDir(), "origin")
	gitIn(t, "", "init", "-q", origin)
	m := NewManager(execx.NewOSRunner())

	cloned, err := m.EnsureRepo(context.Background(), "~/code/app", origin)
	if err != nil || !cloned {
		t.Fatalf("expected a clone, cloned=%v err=%v", cloned, err)
	}
	if _, err := os.Stat(filepath.Join(home, "code", "app", ".git")); err != nil {
		t.Fatalf("clone is not under home: %v", err)
	}
	cloned, err = m.EnsureRepo(context.Background(), "~/code/app", "")
	if err != nil || cloned {
		t.Fatalf("an existing repo must be left alone, cloned=%v err=%v", cloned, err)
	}
	if got := ResolveRepoPath(model.Project{LocalPath: "~/code/app"}, "local", nil); got != filepath.Join(home, "code", "app") {
		t.Fatalf("home was not expanded: %s", got)
	}
}

func TestEnsureRepoExplainsWhatIsMissing(t *testing.T) {
	m := NewManager(execx.NewOSRunner())
	missing := filepath.Join(t.TempDir(), "nope")
	if _, err := m.EnsureRepo(context.Background(), missing, ""); err == nil || !strings.Contains(err.Error(), "no remote url") {
		t.Fatalf("expected a clear error, got %v", err)
	}
	if _, err := m.EnsureRepo(context.Background(), missing, filepath.Join(t.TempDir(), "gone")); err == nil {
		t.Fatal("expected the failed clone to surface")
	}
}
