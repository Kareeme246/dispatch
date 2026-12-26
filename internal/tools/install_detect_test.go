package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/execx"
)

func detectAt(path string) DetectOptions {
	return DetectOptions{
		ExePath:     path,
		HomeDir:     "/Users/alice",
		HasGo:       true,
		DirWritable: func(string) bool { return true },
		PathExists:  func(string) bool { return false },
	}
}

func TestOnlyModuleCacheBuildsCountAsGoInstalls(t *testing.T) {
	cases := []struct {
		name string
		main debug.Module
		want string
	}{
		{"go install", debug.Module{Version: "v0.4.0", Sum: "h1:abc="}, "v0.4.0"},
		{"checkout build at a tag", debug.Module{Version: "v0.4.0"}, ""},
		{"release archive", debug.Module{Version: "v0.4.0+dirty"}, ""},
		{"checkout build past a tag", debug.Module{Version: "v0.4.1-0.20261222203608-a683850deeba"}, ""},
	}
	for _, tc := range cases {
		if got := moduleInstallVersionFromInfo(&debug.BuildInfo{Main: tc.main}); got != tc.want {
			t.Errorf("%s: module install version = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestDetectInstallEdgeCases(t *testing.T) {
	const goInstall = "go install github.com/Kareeme246/dispatch/cmd/dispatch@latest"

	secondGopath := detectAt("/work/bin/dispatch")
	secondGopath.Env = func(key string) string {
		return map[string]string{"GOPATH": "/first:/work"}[key]
	}
	firstGopath := secondGopath
	firstGopath.ExePath = "/first/bin/dispatch"
	moved := detectAt("/Users/alice/bin/dispatch")
	moved.CurrentVersion, moved.ModuleVersion = "v0.4.0", "v0.4.0"
	linkedCheckout := detectAt("/Users/alice/go/bin/dispatch")
	linkedCheckout.ResolvedPath = "/src/dispatch/dispatch"
	linkedCheckout.PathExists = func(p string) bool { return p == "/src/dispatch/.git" }
	unwritableDefault := detectAt("/Users/alice/.local/bin/dispatch")
	unwritableDefault.DirWritable = func(string) bool { return false }

	cases := []struct {
		name    string
		opts    DetectOptions
		method  InstallMethod
		canSelf bool
		command string
	}{
		{"second GOPATH entry", secondGopath, InstallMethodGo, true, "GOBIN=/work/bin " + goInstall},
		{"first GOPATH entry", firstGopath, InstallMethodGo, true, goInstall},
		{"moved go install", moved, InstallMethodGo, true, "GOBIN=/Users/alice/bin " + goInstall},
		{"go bin symlink into a checkout", linkedCheckout, InstallMethodDev, false, "git pull && make build"},
		{"go run from the build cache", detectAt("/Users/alice/Library/Caches/go-build/ab/abcd-d/dispatch"), InstallMethodDev, false, scriptInstallCommand("", true)},
		{"directory that only looks like a build cache", detectAt("/opt/go-builders/dispatch"), InstallMethodScript, true, scriptInstallCommand("/opt/go-builders", true)},
		{"renamed binary", detectAt("/opt/bin/dispatch-old"), InstallMethodUnknown, false, scriptInstallCommand("", true)},
		{"directory that needs quoting", detectAt("/opt/my apps/dispatch"), InstallMethodScript, true, "curl -fsSL " + InstallScriptURL + " | DISPATCH_INSTALL_DIR='/opt/my apps' sh"},
		{"unlocatable binary", DetectOptions{}, InstallMethodUnknown, false, scriptInstallCommand("", true)},
		{"unwritable default directory", unwritableDefault, InstallMethodScript, false, scriptInstallCommand("/Users/alice/.local/bin", false)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DetectInstallInfo(tc.opts)
			if got.Method != tc.method || got.CanSelfUpdate != tc.canSelf || got.UpdateCommand != tc.command {
				t.Fatalf("got method=%s self=%v command=%q, want %s %v %q", got.Method, got.CanSelfUpdate, got.UpdateCommand, tc.method, tc.canSelf, tc.command)
			}
			if !got.CanSelfUpdate && got.Reason == "" {
				t.Fatal("notify-only installs must explain why")
			}
		})
	}
}

func TestDirtyAndDevelopmentVersionsCompareByReleaseBase(t *testing.T) {
	cases := []struct {
		current string
		latest  string
		newer   bool
	}{
		{"v0.4.0-dirty", "v0.4.0", false},
		{"v0.4.0-dirty", "v0.5.0", true},
		{"v0.4.0-3-gabc1234-dirty", "v0.4.0", false},
		{"v0.4.0+dirty", "v0.4.0", false},
		{"v0.4.1-0.20261222203608-a683850deeba", "v0.4.0", false},
		{"v0.4.1-0.20261222203608-a683850deeba", "v0.4.1", true},
		{"abc1234-dirty", "v0.5.0", false},
	}
	for _, tc := range cases {
		if got := IsNewerVersion(tc.current, tc.latest); got != tc.newer {
			t.Errorf("IsNewerVersion(%q, %q) = %v, want %v", tc.current, tc.latest, got, tc.newer)
		}
	}
}

func TestShortVersion(t *testing.T) {
	for in, want := range map[string]string{
		"0.4.0":                                      "0.4.0",
		"v0.4.0-3-gabc1234-dirty":                    "v0.4.0-3-gabc1234-dirty",
		"v0.4.1-0.20261222203608-a683850deeba":       "dev a683850",
		"v0.4.1-0.20261222203608-a683850deeba+dirty": "dev a683850-dirty",
	} {
		if got := ShortVersion(in); got != want {
			t.Errorf("ShortVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNotifyOnlyInstallsNeverMutate(t *testing.T) {
	for _, path := range []string{"", "/opt/bin/dispatch-old", "/tmp/go-build1/b001/exe/dispatch"} {
		runner := &fakeRunner{
			installed: map[string]string{"gh": "/bin/gh", "go": "/bin/go"},
			fn: func(name string, _ []string) ([]byte, []byte, error) {
				if name != "gh" {
					t.Fatalf("unexpected command %q for %q", name, path)
				}
				return []byte("v0.5.0\n"), nil, nil
			},
		}
		mgr := NewManager(runner)
		mgr.SetDetectOptionsFn(func(string) DetectOptions { return detectAt(path) })
		res, err := mgr.SelfUpdateWithOptions(context.Background(), SelfUpdateOptions{CurrentVersion: "0.4.0", Force: true})
		if err != nil || res.Updated || !strings.Contains(res.Output, res.UpdateCommand) {
			t.Fatalf("path %q: res=%+v err=%v", path, res, err)
		}
	}
}

func TestExplicitCheckReportsUnknownOutcomes(t *testing.T) {
	tag := "v0.5.0"
	runner := &fakeRunner{
		installed: map[string]string{"gh": "/bin/gh"},
		fn: func(name string, _ []string) ([]byte, []byte, error) {
			if name == "gh" && tag != "" {
				return []byte(tag), nil, nil
			}
			return nil, nil, errors.New("offline")
		},
	}
	mgr := NewManager(runner)
	check := func(version string) (SelfUpdateResult, error) {
		return mgr.SelfUpdateWithOptions(context.Background(), SelfUpdateOptions{CurrentVersion: version, CheckOnly: true})
	}
	if res, err := check("v0.4.0-3-gabc1234"); err != nil || !res.UpdateAvail {
		t.Fatalf("dev build behind the release: res=%+v err=%v", res, err)
	}
	if res, err := check("abc1234"); err != nil || res.UpdateAvail || !strings.Contains(res.Output, "no release version") {
		t.Fatalf("untagged build: res=%+v err=%v", res, err)
	}
	tag = ""
	if _, err := check("v0.4.0"); err == nil {
		t.Fatal("a failed lookup must not look like being up to date")
	}
}

func TestStaleCacheSurvivesOfflineRefresh(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "update-check.json")
	old := time.Now().Add(-48 * time.Hour).UTC()
	if err := WriteUpdateCache(cachePath, UpdateCache{CheckedAt: old, LatestVersion: "v0.5.0"}); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(&fakeRunner{fn: func(string, []string) ([]byte, []byte, error) {
		return nil, nil, errors.New("offline")
	}})
	notice := mgr.CheckUpdateCached(context.Background(), cachePath, "0.4.0", DefaultUpdateCheckTTL, false)
	if notice == nil || !notice.UpdateAvail || !notice.CheckedAt.Equal(old) {
		t.Fatalf("expected the stale cached notice, got %+v", notice)
	}
	if forced := mgr.CheckUpdateCached(context.Background(), cachePath, "0.4.0", DefaultUpdateCheckTTL, true); forced != nil {
		t.Fatalf("an explicit check must report the failure, got %+v", forced)
	}
}

func TestReleaseInstallerWithRealShell(t *testing.T) {
	stubs := t.TempDir()
	target := filepath.Join(t.TempDir(), "it's here")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stubs+":/usr/bin:/bin")
	stub := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(stubs, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stub("gh", "echo v0.5.0\n")
	mgr := NewManager(execx.NewOSRunner())
	mgr.SetDetectOptionsFn(func(string) DetectOptions {
		opts := detectAt(filepath.Join(target, "dispatch"))
		opts.DirWritable = nil
		return opts
	})
	update := func() (SelfUpdateResult, error) {
		return mgr.SelfUpdate(context.Background(), "0.4.0", false)
	}

	stub("curl", "echo 'curl: (22) 404' >&2\nexit 22\n")
	if res, err := update(); err == nil || res.Updated {
		t.Fatalf("a failed download must fail the update: res=%+v err=%v", res, err)
	}
	stub("curl", "echo '<html>login</html>'\n")
	if res, err := update(); err == nil || res.Updated {
		t.Fatalf("a non-script response must fail the update: res=%+v err=%v", res, err)
	}
	stub("curl", "echo '#!/bin/sh'\necho 'printf %s \"$DISPATCH_VERSION\" > \"$DISPATCH_INSTALL_DIR/dispatch\"'\n")
	if res, err := update(); err != nil || !res.Updated {
		t.Fatalf("update failed: res=%+v err=%v", res, err)
	}
	if got, err := os.ReadFile(filepath.Join(target, "dispatch")); err != nil || string(got) != "v0.5.0" {
		t.Fatalf("installed %q, err=%v", got, err)
	}
}
