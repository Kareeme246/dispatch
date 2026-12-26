package worktree

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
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

			res, err := mgr.Acquire(context.Background(), "local", "", "/tmp/dev/repo", "dispatch/run-1", "dispatch:run-1")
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

func TestAcquireAndReturnRemoteSSH(t *testing.T) {
	runner := &fakeRunner{stdout: []byte(`{"path":"/tmp/remote/pool/s1/dispatch","slot":"s1","branch":"feat/x"}`)}
	mgr := NewManager(runner)

	res, err := mgr.Acquire(context.Background(), "worker1", "dev@worker1.local", "~/projects/dispatch", "feat/x", "dispatch:42")
	if err != nil {
		t.Fatalf("remote Acquire error: %v", err)
	}
	if res.Path != "/tmp/remote/pool/s1/dispatch" || res.Slot != "s1" {
		t.Fatalf("unexpected LeaseResult: %+v", res)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("expected 1 ssh call, got %d", len(runner.calls))
	}
	c := runner.calls[0]
	if c.name != "ssh" {
		t.Fatalf("expected ssh binary, got %q", c.name)
	}
	wantSSHPrefix := []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=5",
		"-o", "ServerAliveCountMax=2",
		"dev@worker1.local", "sh", "-lc",
	}
	if len(c.args) != len(wantSSHPrefix)+1 || !reflect.DeepEqual(c.args[:len(wantSSHPrefix)], wantSSHPrefix) {
		t.Fatalf("unexpected ssh args prefix: %v", c.args)
	}
	remoteCmd := c.args[len(c.args)-1]
	if !strings.Contains(remoteCmd, remotePathExport) {
		t.Fatalf("expected PATH export in remote Acquire command: %s", remoteCmd)
	}
	if !strings.Contains(remoteCmd, "cd ~/") || !strings.Contains(remoteCmd, "projects/dispatch") {
		t.Fatalf("expected tilde-preserving cd in remote command: %s", remoteCmd)
	}
	if !strings.Contains(remoteCmd, "treehouse get --lease --json -b") || !strings.Contains(remoteCmd, "--lease-holder") {
		t.Fatalf("expected treehouse get flags in remote command: %s", remoteCmd)
	}

	if err := mgr.Return(context.Background(), "local", "", "/tmp/dev/repo", "/tmp/pool/s1/dispatch"); err != nil {
		t.Fatalf("local Return error: %v", err)
	}
	localRet := runner.calls[1]
	if localRet.name != "treehouse" || localRet.dir != "/tmp/dev/repo" || !reflect.DeepEqual(localRet.args, []string{"return", "/tmp/pool/s1/dispatch"}) {
		t.Fatalf("unexpected local Return call: %+v", localRet)
	}

	if err := mgr.Return(context.Background(), "worker1", "dev@worker1.local", "~/projects/dispatch", "/tmp/remote/pool/s1/dispatch"); err != nil {
		t.Fatalf("remote Return error: %v", err)
	}
	remoteRet := runner.calls[2]
	remoteRetCmd := remoteRet.args[len(remoteRet.args)-1]
	if remoteRet.name != "ssh" || remoteRet.args[8] != "dev@worker1.local" || !strings.Contains(remoteRetCmd, remotePathExport) || !strings.Contains(remoteRetCmd, "treehouse return") {
		t.Fatalf("unexpected remote Return call: %+v", remoteRet)
	}
	if strings.Contains(remoteRetCmd, "--force") {
		t.Fatalf("expected unforced remote return without --force: %s", remoteRetCmd)
	}

	if err := mgr.ReturnForce(context.Background(), "local", "", "/tmp/dev/repo", "/tmp/pool/s1/dispatch"); err != nil {
		t.Fatalf("local ReturnForce error: %v", err)
	}
	if got := runner.calls[3]; !reflect.DeepEqual(got.args, []string{"return", "--force", "/tmp/pool/s1/dispatch"}) {
		t.Fatalf("unexpected local ReturnForce call: %+v", got)
	}
	if err := mgr.ReturnForce(context.Background(), "worker1", "dev@worker1.local", "~/projects/dispatch", "/tmp/remote/pool/s1/dispatch"); err != nil {
		t.Fatalf("remote ReturnForce error: %v", err)
	}
	if got := runner.calls[4]; !strings.Contains(got.args[len(got.args)-1], "treehouse return --force ") || !strings.Contains(got.args[len(got.args)-1], "/tmp/remote/pool/s1/dispatch") {
		t.Fatalf("unexpected remote ReturnForce call: %+v", got)
	}
}

func TestSyncPromptToRemote(t *testing.T) {
	runner := &fakeRunner{}
	mgr := NewManager(runner)
	prompt := []byte("Line 1 with 'quotes' and $VARS\nLine 2\n")

	promptPath, err := mgr.SyncPromptToRemote(context.Background(), "worker1.local", "~/.dispatch/runs/run-9", prompt)
	if err != nil {
		t.Fatalf("SyncPromptToRemote error: %v", err)
	}
	if promptPath != "~/.dispatch/runs/run-9/prompt.md" {
		t.Fatalf("unexpected promptPath: %q", promptPath)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("expected 1 ssh call, got %d", len(runner.calls))
	}
	c := runner.calls[0]
	if c.name != "ssh" || c.args[0] != "-o" || c.args[1] != "BatchMode=yes" || c.args[8] != "worker1.local" {
		t.Fatalf("unexpected ssh call: %+v", c)
	}
	encoded := base64.StdEncoding.EncodeToString(prompt)
	syncCmd := c.args[len(c.args)-1]
	if !strings.Contains(syncCmd, remotePathExport) || !strings.Contains(syncCmd, "mkdir -p") || !strings.Contains(syncCmd, "artifacts") || !strings.Contains(syncCmd, encoded) || !strings.Contains(syncCmd, "base64") {
		t.Fatalf("expected PATH export + mkdir + artifacts + base64 payload in command: %s", syncCmd)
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
	res, err := mgr.Acquire(context.Background(), "local", "", "/tmp/dev/repo", "dispatch/run-9", "dispatch:run-9")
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

func TestAcquireFallbackUnknownFlagsRemote(t *testing.T) {
	runner := &fakeRunner{}
	runner.runFn = func(_ string, name string, args ...string) ([]byte, []byte, error) {
		if name != "ssh" {
			return nil, nil, errors.New("expected ssh")
		}
		remoteCmd := args[len(args)-1]
		if !strings.Contains(remoteCmd, remotePathExport) {
			t.Errorf("remote command missing PATH export: %s", remoteCmd)
		}
		if strings.Contains(remoteCmd, "treehouse get") && strings.Contains(remoteCmd, "-b ") {
			return nil, []byte("Error: unknown shorthand flag: 'b' in -b"), errors.New("exit status 1")
		}
		if strings.Contains(remoteCmd, "treehouse get") {
			return []byte(`{"path":"/tmp/remote/pool/s2/dispatch","slot":"s2","branch":"main"}`), nil, nil
		}
		if strings.Contains(remoteCmd, "git -C") && strings.Contains(remoteCmd, "checkout -B") {
			return []byte(""), nil, nil
		}
		return nil, nil, errors.New("unexpected remote command: " + remoteCmd)
	}

	mgr := NewManager(runner)
	res, err := mgr.Acquire(context.Background(), "worker1", "dev@worker1.local", "~/projects/dispatch", "feat/fallback", "dispatch:77")
	if err != nil {
		t.Fatalf("Acquire remote fallback error: %v", err)
	}
	if res.Path != "/tmp/remote/pool/s2/dispatch" || res.Slot != "s2" || res.Branch != "feat/fallback" {
		t.Fatalf("unexpected remote LeaseResult: %+v", res)
	}
	if len(runner.calls) != 3 {
		t.Fatalf("expected 3 ssh calls (2 treehouse + 1 git checkout), got %d", len(runner.calls))
	}
	if strings.Contains(runner.calls[1].args[len(runner.calls[1].args)-1], " -b ") {
		t.Errorf("second remote treehouse call should omit -b: %s", runner.calls[1].args[len(runner.calls[1].args)-1])
	}
	if !strings.Contains(runner.calls[1].args[len(runner.calls[1].args)-1], "--lease-holder") {
		t.Errorf("second remote treehouse call should retain --lease-holder: %s", runner.calls[1].args[len(runner.calls[1].args)-1])
	}
	checkoutCmd := runner.calls[2].args[len(runner.calls[2].args)-1]
	if !strings.Contains(checkoutCmd, "git -C") || !strings.Contains(checkoutCmd, "/tmp/remote/pool/s2/dispatch") || !strings.Contains(checkoutCmd, "checkout -B") || !strings.Contains(checkoutCmd, "feat/fallback") {
		t.Errorf("unexpected remote checkout command: %s", checkoutCmd)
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

func TestEnsureRemoteRepoClonesWhenMissing(t *testing.T) {
	r := &fakeRunner{stdout: []byte("dispatch:cloned\n")}
	m := NewManager(r)
	cloned, err := m.EnsureRemoteRepo(context.Background(), "pro16", "pro16.local", "~/Code/Projects/dispatch", "git@github.com:o/dispatch.git")
	if err != nil {
		t.Fatalf("EnsureRemoteRepo: %v", err)
	}
	if !cloned {
		t.Fatalf("expected cloned=true")
	}
	if len(r.calls) != 1 || r.calls[0].name != "ssh" {
		t.Fatalf("expected one ssh call, got %+v", r.calls)
	}
	remoteCmd := r.calls[0].args[len(r.calls[0].args)-1]
	for _, want := range []string{"test -e ~/", "git clone --quiet --", "git@github.com:o/dispatch.git", "Code/Projects/dispatch"} {
		if !strings.Contains(remoteCmd, want) {
			t.Fatalf("remote command missing %q: %s", want, remoteCmd)
		}
	}
}

func TestEnsureRemoteRepoExistingRepoIsNoop(t *testing.T) {
	r := &fakeRunner{}
	m := NewManager(r)
	cloned, err := m.EnsureRemoteRepo(context.Background(), "pro16", "pro16.local", "~/Code/Projects/dispatch", "git@github.com:o/dispatch.git")
	if err != nil || cloned {
		t.Fatalf("expected no clone and no error, got cloned=%v err=%v", cloned, err)
	}
}

func TestEnsureRemoteRepoLocalHostSkips(t *testing.T) {
	r := &fakeRunner{}
	m := NewManager(r)
	if _, err := m.EnsureRemoteRepo(context.Background(), "local", "", "/tmp/x", "git@github.com:o/x.git"); err != nil {
		t.Fatalf("EnsureRemoteRepo local: %v", err)
	}
	if len(r.calls) != 0 {
		t.Fatalf("expected no commands for local host, got %+v", r.calls)
	}
}

func TestEnsureRemoteRepoCloneFailureSurfaces(t *testing.T) {
	r := &fakeRunner{err: errors.New("exit status 128"), stderr: []byte("Permission denied (publickey).")}
	m := NewManager(r)
	_, err := m.EnsureRemoteRepo(context.Background(), "pro16", "pro16.local", "~/Code/Projects/dispatch", "git@github.com:o/dispatch.git")
	if err == nil || !strings.Contains(err.Error(), "remote git clone") || !strings.Contains(err.Error(), "publickey") {
		t.Fatalf("expected clone error with stderr, got %v", err)
	}
}
