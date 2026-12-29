package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/model"
)

type call struct {
	dir  string
	name string
	args []string
}

type fakeRunner struct {
	calls  []call
	stdout []byte
	stderr []byte
	err    error
	runFn  func(dir string, name string, args ...string) ([]byte, []byte, error)
}

func (f *fakeRunner) Run(_ context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	f.calls = append(f.calls, call{
		dir:  dir,
		name: name,
		args: append([]string(nil), args...),
	})
	if f.runFn != nil {
		return f.runFn(dir, name, args...)
	}
	return f.stdout, f.stderr, f.err
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	return "/usr/local/bin/" + file, nil
}

func TestAcquireLocalAndJSONVariants(t *testing.T) {
	cases := []struct {
		name       string
		stdout     string
		wantPath   string
		wantSlot   string
		wantBranch string
	}{
		{
			name:       "standard path and slot",
			stdout:     `{"path":"/tmp/pool/slot-1/dispatch","slot":"slot-1","branch":"feat/abc"}`,
			wantPath:   "/tmp/pool/slot-1/dispatch",
			wantSlot:   "slot-1",
			wantBranch: "feat/abc",
		},
		{
			name:       "worktree_path and name",
			stdout:     `{"worktree_path":"/tmp/pool/slot-2/dispatch","name":"slot-2"}`,
			wantPath:   "/tmp/pool/slot-2/dispatch",
			wantSlot:   "slot-2",
			wantBranch: "dispatch/run-1",
		},
		{
			name:       "worktree string key",
			stdout:     `{"worktree":"/tmp/pool/slot-3/dispatch"}`,
			wantPath:   "/tmp/pool/slot-3/dispatch",
			wantSlot:   "",
			wantBranch: "dispatch/run-1",
		},
		{
			name:       "plain single line path fallback",
			stdout:     "/tmp/pool/slot-4/dispatch\n",
			wantPath:   "/tmp/pool/slot-4/dispatch",
			wantSlot:   "",
			wantBranch: "dispatch/run-1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{stdout: []byte(tc.stdout)}
			mgr := NewManager(runner)

			res, err := mgr.Acquire(context.Background(), "/tmp/dev/repo", "dispatch/run-1", "dispatch:run-1")
			if err != nil {
				t.Fatalf("Acquire error: %v", err)
			}
			if res.Path != tc.wantPath || res.Slot != tc.wantSlot || res.Branch != tc.wantBranch {
				t.Fatalf("got %+v, want path=%q slot=%q branch=%q", res, tc.wantPath, tc.wantSlot, tc.wantBranch)
			}
			if len(runner.calls) != 1 {
				t.Fatalf("expected 1 call, got %d", len(runner.calls))
			}
			c := runner.calls[0]
			if c.dir != "/tmp/dev/repo" || c.name != "treehouse" {
				t.Fatalf("unexpected call target: %+v", c)
			}
			wantArgs := []string{"get", "--lease", "--json", "-b", "dispatch/run-1", "--lease-holder", "dispatch:run-1"}
			if !reflect.DeepEqual(c.args, wantArgs) {
				t.Fatalf("expected args %v, got %v", wantArgs, c.args)
			}
		})
	}
}

func TestReturnPlainAndForced(t *testing.T) {
	runner := &fakeRunner{}
	mgr := NewManager(runner)
	if err := mgr.Return(context.Background(), "/tmp/dev/repo", "/tmp/pool/s1/dispatch"); err != nil {
		t.Fatalf("Return error: %v", err)
	}
	if got := runner.calls[0]; got.name != "treehouse" || got.dir != "/tmp/dev/repo" || !reflect.DeepEqual(got.args, []string{"return", "/tmp/pool/s1/dispatch"}) {
		t.Fatalf("unexpected Return call: %+v", got)
	}
	if err := mgr.ReturnForce(context.Background(), "/tmp/dev/repo", "/tmp/pool/s1/dispatch"); err != nil {
		t.Fatalf("ReturnForce error: %v", err)
	}
	if got := runner.calls[1]; !reflect.DeepEqual(got.args, []string{"return", "--force", "/tmp/pool/s1/dispatch"}) {
		t.Fatalf("unexpected ReturnForce call: %+v", got)
	}
}

func TestAcquireFallbackUnknownFlagsLocal(t *testing.T) {
	runner := &fakeRunner{}
	runner.runFn = func(_ string, name string, args ...string) ([]byte, []byte, error) {
		if name == "treehouse" {
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "-b") {
				return nil, []byte("Error: unknown shorthand flag: 'b' in -b"), errors.New("exit status 1")
			}
			if strings.Contains(joined, "--lease-holder") {
				return nil, []byte("Error: unknown flag: --lease-holder"), errors.New("exit status 1")
			}
			return []byte(`{"path":"/tmp/pool/slot-9/dispatch","slot":"slot-9"}`), nil, nil
		}
		if name == "git" {
			return []byte("Switched to a new branch 'dispatch/run-9'\n"), nil, nil
		}
		return nil, nil, errors.New("unexpected command")
	}

	mgr := NewManager(runner)
	res, err := mgr.Acquire(context.Background(), "/tmp/dev/repo", "dispatch/run-9", "dispatch:run-9")
	if err != nil {
		t.Fatalf("Acquire local fallback error: %v", err)
	}
	if res.Path != "/tmp/pool/slot-9/dispatch" || res.Slot != "slot-9" || res.Branch != "dispatch/run-9" {
		t.Fatalf("unexpected LeaseResult: %+v", res)
	}
	if len(runner.calls) != 4 {
		t.Fatalf("expected 4 calls (3 treehouse + 1 git), got %d: %+v", len(runner.calls), runner.calls)
	}
	wantFirst := []string{"get", "--lease", "--json", "-b", "dispatch/run-9", "--lease-holder", "dispatch:run-9"}
	wantSecond := []string{"get", "--lease", "--json", "--lease-holder", "dispatch:run-9"}
	wantThird := []string{"get", "--lease", "--json"}
	wantFourth := []string{"-C", "/tmp/pool/slot-9/dispatch", "checkout", "-B", "dispatch/run-9"}
	if !reflect.DeepEqual(runner.calls[0].args, wantFirst) {
		t.Errorf("call 0 args = %v, want %v", runner.calls[0].args, wantFirst)
	}
	if !reflect.DeepEqual(runner.calls[1].args, wantSecond) {
		t.Errorf("call 1 args = %v, want %v", runner.calls[1].args, wantSecond)
	}
	if !reflect.DeepEqual(runner.calls[2].args, wantThird) {
		t.Errorf("call 2 args = %v, want %v", runner.calls[2].args, wantThird)
	}
	if runner.calls[3].name != "git" || !reflect.DeepEqual(runner.calls[3].args, wantFourth) {
		t.Errorf("call 3 = %+v, want git %v", runner.calls[3], wantFourth)
	}
}

func TestResolveRepoPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir error: %v", err)
	}
	localPath := filepath.Join(home, "projects", "dispatch")

	proj := model.Project{
		Name:      "dispatch",
		LocalPath: localPath,
		HostPaths: map[string]string{
			"studio": "/Volumes/Work/dispatch",
		},
	}
	cfg := &config.Config{
		Hosts: []config.HostConfig{
			{Alias: "worker1", ResourceHost: "worker1.local", ProjectsRoot: "/srv/projects/"},
			{Alias: "mini", ResourceHost: "mini.local"},
		},
	}

	if got := ResolveRepoPath(proj, "", cfg); got != localPath {
		t.Fatalf("empty host: got %q, want %q", got, localPath)
	}
	if got := ResolveRepoPath(proj, "local", cfg); got != localPath {
		t.Fatalf("local host: got %q, want %q", got, localPath)
	}
	if got := ResolveRepoPath(proj, "studio", cfg); got != "/Volumes/Work/dispatch" {
		t.Fatalf("HostPaths override: got %q", got)
	}
	if got := ResolveRepoPath(proj, "worker1", cfg); got != "/srv/projects/dispatch" {
		t.Fatalf("ProjectsRoot fallback: got %q", got)
	}
	if got := ResolveRepoPath(proj, "worker1.local", cfg); got != "/srv/projects/dispatch" {
		t.Fatalf("ProjectsRoot via resource_host: got %q", got)
	}
	if got := ResolveRepoPath(proj, "mini", cfg); got != "~/projects/dispatch" {
		t.Fatalf("collapsed home fallback: got %q, want ~/projects/dispatch", got)
	}
}

func TestFindByBranchFindsLinkedWorktree(t *testing.T) {
	ctx := context.Background()
	runner := execx.NewOSRunner()
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	wt := filepath.Join(root, "wt-1")
	runGit := func(dir string, args ...string) {
		t.Helper()
		if _, stderr, err := runner.Run(ctx, dir, "git", args...); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, stderr)
		}
	}
	runGit(root, "init", "-b", "main", repo)
	runGit(repo, "config", "user.name", "Test")
	runGit(repo, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", "README.md")
	runGit(repo, "commit", "-m", "init")
	runGit(repo, "worktree", "add", "-b", "dispatch/off-26-1234", wt)

	mgr := NewManager(runner)
	got, err := mgr.FindByBranch(ctx, repo, "dispatch/off-26-1234")
	if err != nil {
		t.Fatalf("FindByBranch: %v", err)
	}
	wantReal, _ := filepath.EvalSymlinks(wt)
	gotReal, _ := filepath.EvalSymlinks(got)
	if gotReal != wantReal {
		t.Fatalf("FindByBranch = %q (%q), want %q (%q)", got, gotReal, wt, wantReal)
	}
	if primary, err := mgr.FindByBranch(ctx, repo, "main"); err != nil || primary != "" {
		t.Fatalf("expected main worktree to be skipped, got %q err=%v", primary, err)
	}
	if missing, err := mgr.FindByBranch(ctx, repo, "dispatch/does-not-exist"); err != nil || missing != "" {
		t.Fatalf("expected empty result for missing branch, got %q err=%v", missing, err)
	}
}

func TestFindByBranchSkipsPrunableWorktree(t *testing.T) {
	ctx := context.Background()
	runner := execx.NewOSRunner()
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	wtPrunable := filepath.Join(root, "wt-prunable")
	wtLive := filepath.Join(root, "wt-live")
	runGit := func(dir string, args ...string) {
		t.Helper()
		if _, stderr, err := runner.Run(ctx, dir, "git", args...); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, stderr)
		}
	}
	runGit(root, "init", "-b", "main", repo)
	runGit(repo, "config", "user.name", "Test")
	runGit(repo, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", "README.md")
	runGit(repo, "commit", "-m", "init")
	runGit(repo, "worktree", "add", "-b", "dispatch/prunable-1", wtPrunable)
	runGit(repo, "worktree", "add", "-b", "dispatch/live-2", wtLive)
	if err := os.RemoveAll(wtPrunable); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(runner)
	if got, err := mgr.FindByBranch(ctx, repo, "dispatch/prunable-1"); err != nil || got != "" {
		t.Fatalf("expected prunable worktree to be skipped, got %q err=%v", got, err)
	}
	got, err := mgr.FindByBranch(ctx, repo, "dispatch/live-2")
	if err != nil {
		t.Fatalf("FindByBranch live: %v", err)
	}
	wantReal, _ := filepath.EvalSymlinks(wtLive)
	gotReal, _ := filepath.EvalSymlinks(got)
	if gotReal != wantReal {
		t.Fatalf("FindByBranch live = %q (%q), want %q (%q)", got, gotReal, wtLive, wantReal)
	}
}
