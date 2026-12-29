package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSemverComparisonAndValidation(t *testing.T) {
	if !IsNewerVersion("0.1.0", "v0.2.0") {
		t.Fatal("expected v0.2.0 newer than 0.1.0")
	}
	if !IsNewerVersion("0.1.0-test", "v0.2.0") {
		t.Fatal("expected v0.2.0 newer than 0.1.0-test")
	}
	if !IsNewerVersion("v0.2.0-rc.1", "v0.2.0") {
		t.Fatal("expected v0.2.0 newer than prerelease v0.2.0-rc.1")
	}
	if IsNewerVersion("v0.2.0", "v0.2.0") {
		t.Fatal("expected equal versions not newer")
	}
	if IsNewerVersion("v0.3.0", "v0.2.0") {
		t.Fatal("expected older v0.2.0 not newer than v0.3.0")
	}
	if IsNewerVersion("v0.2.0-3-gabc1234", "v0.2.0") {
		t.Fatal("expected git-describe commits ahead of v0.2.0 not older than v0.2.0")
	}
	if !IsNewerVersion("v0.2.0-3-gabc1234", "v0.3.0") {
		t.Fatal("expected v0.3.0 newer than v0.2.0-3-gabc1234")
	}
	if IsNewerVersion("dev", "v0.2.0") {
		t.Fatal("expected unparseable dev not reported as semver-older")
	}

	for _, dev := range []string{"", "dev", "0.1.0-dev", "v0.2.0-dirty", "v0.2.0-3-gabc1234", "v0.2.0-3-gabc1234-dirty", "v0.2.0+dirty", "v0.2.1-0.20261222203608-a683850deeba", "v0.3.0-rc.1.0.20261222203608-a683850deeba+dirty", "abc1234", "(devel)"} {
		if !IsDevVersion(dev) {
			t.Errorf("expected IsDevVersion(%q) == true", dev)
		}
	}
	for _, rel := range []string{"0.2.0", "v0.2.0", "v1.2.3-rc.1"} {
		if IsDevVersion(rel) {
			t.Errorf("expected IsDevVersion(%q) == false", rel)
		}
	}

	for _, good := range []string{"v0.2.0", "0.2.0", "v1.10.2-rc.1"} {
		if !IsValidReleaseTag(good) {
			t.Errorf("expected IsValidReleaseTag(%q) == true", good)
		}
	}
	for _, bad := range []string{"", "v0.2.0; rm -rf /", "$(id)", "v0.2.0\necho hi", "v0.2.0..1", "not-a-tag"} {
		if IsValidReleaseTag(bad) {
			t.Errorf("expected IsValidReleaseTag(%q) == false", bad)
		}
	}
}

func TestCompareReleasesUsesTheBaseVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
		ok   bool
	}{
		{"v0.6.0", "v0.7.0", -1, true},
		{"v0.7.0", "0.6.0", 1, true},
		{"v0.6.0", "v0.6.0", 0, true},
		{"v0.6.0", "v0.7.0-1-ge3fcfd8", -1, true},
		{"v0.7.0", "v0.7.0-1-ge3fcfd8", 0, true},
		{"v0.7.0-3-gabc1234-dirty", "v0.7.0+dirty", 0, true},
		{"v0.6.0-1-ge3fcfd8+dirty", "v0.6.0", 0, true},
		{"v0.7.0-rc.1", "v0.7.0", -1, true},
		{"0.1.0-dev", "v0.6.0", 0, false},
		{"v0.6.0", "0.1.0-dev", 0, false},
		{"v0.6.0-dev", "v0.6.0", 0, false},
		{"v0.6.0-dev+dirty", "v0.6.0", 0, false},
		{"v0.6.0-dev-dirty", "v0.6.0", 0, false},
		{"v0.6.1-0.20261229120000-a683850deeba", "v0.6.0", 0, false},
		{"v0.6.0", "v0.6.1-0.20261229120000-a683850deeba", 0, false},
		{"v0.3.0-rc.1.0.20261222203608-a683850deeba+dirty", "v0.3.0", 0, false},
		{"dev", "v0.7.0", 0, false},
		{"v0.7.0", "", 0, false},
	}
	for _, tc := range cases {
		got, ok := CompareReleases(tc.a, tc.b)
		if got != tc.want || ok != tc.ok {
			t.Errorf("CompareReleases(%q, %q) = %d, %v; want %d, %v", tc.a, tc.b, got, ok, tc.want, tc.ok)
		}
	}
}

func TestResolveBuildVersionFromInfo(t *testing.T) {
	info := &debug.BuildInfo{
		Main: debug.Module{Version: "v0.4.2"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "abcdef1234567890"},
			{Key: "vcs.time", Value: "2026-12-01T10:00:00Z"},
			{Key: "vcs.modified", Value: "true"},
		},
	}
	v, c, d := resolveBuildVersionFromInfo("0.1.0-dev", "none", "unknown", info)
	if v != "v0.4.2" || c != "abcdef1-dirty" || d != "2026-12-01T10:00:00Z" {
		t.Fatalf("unexpected resolved build version: v=%q c=%q d=%q", v, c, d)
	}

	v2, c2, d2 := resolveBuildVersionFromInfo("v0.5.0", "1111111", "2026-12-20T00:00:00Z", info)
	if v2 != "v0.5.0" || c2 != "1111111" || d2 != "2026-12-20T00:00:00Z" {
		t.Fatalf("expected explicit ldflags preserved: v=%q c=%q d=%q", v2, c2, d2)
	}
}

func TestDetectInstallInfoMatrix(t *testing.T) {
	alwaysWritable := func(string) bool { return true }
	neverWritable := func(string) bool { return false }
	noPath := func(string) bool { return false }

	cases := []struct {
		name      string
		opts      DetectOptions
		wantMeth  InstallMethod
		wantSelf  bool
		wantCmdIn string
	}{
		{
			name: "homebrew apple silicon",
			opts: DetectOptions{
				ExePath:      "/opt/homebrew/bin/dispatch",
				ResolvedPath: "/opt/homebrew/Cellar/dispatch/0.2.0/bin/dispatch",
				HomeDir:      "/Users/alice",
				HasGo:        true,
				DirWritable:  alwaysWritable,
				PathExists:   noPath,
			},
			wantMeth:  InstallMethodHomebrew,
			wantSelf:  false,
			wantCmdIn: "brew upgrade dispatch",
		},
		{
			name: "homebrew intel",
			opts: DetectOptions{
				ExePath:      "/usr/local/bin/dispatch",
				ResolvedPath: "/usr/local/Cellar/dispatch/0.2.0/bin/dispatch",
				HomeDir:      "/Users/alice",
				DirWritable:  alwaysWritable,
				PathExists:   noPath,
			},
			wantMeth:  InstallMethodHomebrew,
			wantSelf:  false,
			wantCmdIn: "brew upgrade dispatch",
		},
		{
			name: "linuxbrew",
			opts: DetectOptions{
				ExePath:      "/home/linuxbrew/.linuxbrew/bin/dispatch",
				ResolvedPath: "/home/linuxbrew/.linuxbrew/Cellar/dispatch/0.2.0/bin/dispatch",
				HomeDir:      "/home/alice",
				DirWritable:  alwaysWritable,
				PathExists:   noPath,
			},
			wantMeth:  InstallMethodHomebrew,
			wantSelf:  false,
			wantCmdIn: "brew upgrade dispatch",
		},
		{
			name: "go install default gopath",
			opts: DetectOptions{
				ExePath:      "/Users/alice/go/bin/dispatch",
				ResolvedPath: "/Users/alice/go/bin/dispatch",
				HomeDir:      "/Users/alice",
				HasGo:        true,
				DirWritable:  alwaysWritable,
				PathExists:   noPath,
			},
			wantMeth:  InstallMethodGo,
			wantSelf:  true,
			wantCmdIn: "go install github.com/Kareeme246/dispatch/cmd/dispatch@latest",
		},
		{
			name: "go install custom gobin without go on path",
			opts: DetectOptions{
				ExePath:      "/opt/gobin/dispatch",
				ResolvedPath: "/opt/gobin/dispatch",
				HomeDir:      "/Users/alice",
				Env: func(k string) string {
					if k == "GOBIN" {
						return "/opt/gobin"
					}
					return ""
				},
				HasGo:       false,
				DirWritable: alwaysWritable,
				PathExists:  noPath,
			},
			wantMeth:  InstallMethodGo,
			wantSelf:  false,
			wantCmdIn: "go install github.com/Kareeme246/dispatch/cmd/dispatch@latest",
		},
		{
			name: "go install detected via build info module version",
			opts: DetectOptions{
				ExePath:        "/Users/alice/bin/dispatch",
				ResolvedPath:   "/Users/alice/bin/dispatch",
				HomeDir:        "/Users/alice",
				CurrentVersion: "v0.2.0",
				ModuleVersion:  "v0.2.0",
				HasGo:          true,
				DirWritable:    alwaysWritable,
				PathExists:     noPath,
			},
			wantMeth:  InstallMethodGo,
			wantSelf:  true,
			wantCmdIn: "go install github.com/Kareeme246/dispatch/cmd/dispatch@latest",
		},
		{
			name: "script default local bin",
			opts: DetectOptions{
				ExePath:      "/Users/alice/.local/bin/dispatch",
				ResolvedPath: "/Users/alice/.local/bin/dispatch",
				HomeDir:      "/Users/alice",
				DirWritable:  alwaysWritable,
				PathExists:   noPath,
			},
			wantMeth:  InstallMethodScript,
			wantSelf:  true,
			wantCmdIn: "curl -fsSL https://raw.githubusercontent.com/Kareeme246/dispatch/main/install.sh | sh",
		},
		{
			name: "script custom dir unwritable",
			opts: DetectOptions{
				ExePath:      "/usr/local/bin/dispatch",
				ResolvedPath: "/usr/local/bin/dispatch",
				HomeDir:      "/Users/alice",
				DirWritable:  neverWritable,
				PathExists:   noPath,
			},
			wantMeth:  InstallMethodScript,
			wantSelf:  false,
			wantCmdIn: "sudo DISPATCH_INSTALL_DIR=/usr/local/bin sh",
		},
		{
			name: "local repo checkout",
			opts: DetectOptions{
				ExePath:      "/Users/alice/code/dispatch/dispatch",
				ResolvedPath: "/Users/alice/code/dispatch/dispatch",
				HomeDir:      "/Users/alice",
				DirWritable:  alwaysWritable,
				PathExists: func(p string) bool {
					return p == "/Users/alice/code/dispatch/.git"
				},
			},
			wantMeth:  InstallMethodDev,
			wantSelf:  false,
			wantCmdIn: "git pull && make build",
		},
		{
			name: "go run temp binary",
			opts: DetectOptions{
				ExePath:      "/tmp/go-build12345/b001/exe/dispatch",
				ResolvedPath: "/tmp/go-build12345/b001/exe/dispatch",
				HomeDir:      "/Users/alice",
				DirWritable:  alwaysWritable,
				PathExists:   noPath,
			},
			wantMeth:  InstallMethodDev,
			wantSelf:  false,
			wantCmdIn: "install.sh",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DetectInstallInfo(tc.opts)
			if got.Method != tc.wantMeth {
				t.Fatalf("Method = %q, want %q (full: %+v)", got.Method, tc.wantMeth, got)
			}
			if got.CanSelfUpdate != tc.wantSelf {
				t.Fatalf("CanSelfUpdate = %v, want %v (full: %+v)", got.CanSelfUpdate, tc.wantSelf, got)
			}
			if !strings.Contains(got.UpdateCommand, tc.wantCmdIn) {
				t.Fatalf("UpdateCommand = %q, want substring %q", got.UpdateCommand, tc.wantCmdIn)
			}
		})
	}
}

func TestSelfUpdateByInstallMethod(t *testing.T) {
	t.Run("homebrew notifies without mutating", func(t *testing.T) {
		runner := &fakeRunner{
			installed: map[string]string{"gh": "/opt/homebrew/bin/gh", "go": "/opt/homebrew/bin/go"},
			fn: func(name string, _ []string) ([]byte, []byte, error) {
				if name == "gh" {
					return []byte("v0.3.0\n"), nil, nil
				}
				t.Fatalf("unexpected mutating command %q for homebrew install", name)
				return nil, nil, nil
			},
		}
		mgr := NewManager(runner)
		mgr.SetDetectOptionsFn(func(ver string) DetectOptions {
			return DetectOptions{
				ExePath:        "/opt/homebrew/bin/dispatch",
				ResolvedPath:   "/opt/homebrew/Cellar/dispatch/0.2.0/bin/dispatch",
				CurrentVersion: ver,
			}
		})
		res, err := mgr.SelfUpdateWithOptions(context.Background(), SelfUpdateOptions{CurrentVersion: "0.2.0"})
		if err != nil {
			t.Fatalf("SelfUpdate failed: %v", err)
		}
		if res.Updated || res.CanSelfUpdate || !res.UpdateAvail || res.InstallMethod != InstallMethodHomebrew {
			t.Fatalf("unexpected homebrew result: %+v", res)
		}
		if res.UpdateCommand != HomebrewUpgradeCmd {
			t.Fatalf("expected brew upgrade command, got %q", res.UpdateCommand)
		}
	})

	t.Run("go install runs go install directly without install.sh", func(t *testing.T) {
		runner := &fakeRunner{
			installed: map[string]string{"gh": "/usr/local/bin/gh", "go": "/usr/local/bin/go"},
			fn: func(name string, args []string) ([]byte, []byte, error) {
				switch name {
				case "gh":
					return []byte("v0.3.0\n"), nil, nil
				case "env":
					want := []string{"GOBIN=/Users/alice/go/bin", "go", "install", "-v", "github.com/Kareeme246/dispatch/cmd/dispatch@v0.3.0"}
					if !slices.Equal(args, want) {
						t.Fatalf("env args = %q, want %q", args, want)
					}
					return []byte("installed via go\n"), nil, nil
				default:
					t.Fatalf("unexpected command %s %v for go-install", name, args)
					return nil, nil, nil
				}
			},
		}
		mgr := NewManager(runner)
		mgr.SetDetectOptionsFn(func(ver string) DetectOptions {
			return DetectOptions{
				ExePath:        "/Users/alice/go/bin/dispatch",
				ResolvedPath:   "/Users/alice/go/bin/dispatch",
				HomeDir:        "/Users/alice",
				CurrentVersion: ver,
				HasGo:          true,
				DirWritable:    func(string) bool { return true },
				PathExists:     func(string) bool { return false },
			}
		})
		res, err := mgr.SelfUpdateWithOptions(context.Background(), SelfUpdateOptions{CurrentVersion: "0.2.0"})
		if err != nil {
			t.Fatalf("SelfUpdate failed: %v", err)
		}
		if !res.Updated || res.Method != "go-install" || res.InstallMethod != InstallMethodGo {
			t.Fatalf("unexpected go-install result: %+v", res)
		}
	})

	t.Run("script install targets running binary dir and does not fall back to go install", func(t *testing.T) {
		var sawEnv []string
		runner := &fakeRunner{
			installed: map[string]string{"gh": "/usr/local/bin/gh", "go": "/usr/local/bin/go"},
			fn: func(name string, args []string) ([]byte, []byte, error) {
				switch name {
				case "gh":
					return []byte("v0.3.0\n"), nil, nil
				case "curl":
					return []byte("#!/bin/sh\n"), nil, nil
				case "env":
					sawEnv = args
					return []byte("installed\n"), nil, nil
				}
				t.Fatalf("unexpected command %q", name)
				return nil, nil, nil
			},
		}
		mgr := NewManager(runner)
		mgr.SetDetectOptionsFn(func(ver string) DetectOptions {
			return DetectOptions{
				ExePath:        "/opt/custom/bin/dispatch",
				ResolvedPath:   "/opt/custom/bin/dispatch",
				HomeDir:        "/Users/alice",
				CurrentVersion: ver,
				HasGo:          true,
				DirWritable:    func(string) bool { return true },
				PathExists:     func(string) bool { return false },
			}
		})
		res, err := mgr.SelfUpdateWithOptions(context.Background(), SelfUpdateOptions{CurrentVersion: "0.2.0"})
		if err != nil {
			t.Fatalf("SelfUpdate failed: %v", err)
		}
		if !res.Updated || res.Method != "release-installer" {
			t.Fatalf("unexpected script result: %+v", res)
		}
		want := []string{"DISPATCH_INSTALL_DIR=/opt/custom/bin", "DISPATCH_VERSION=v0.3.0", "sh", "-c", "#!/bin/sh\n"}
		if !slices.Equal(sawEnv, want) {
			t.Fatalf("installer args = %q, want %q", sawEnv, want)
		}

		runner.fn = func(name string, _ []string) ([]byte, []byte, error) {
			if name == "gh" {
				return []byte("v0.3.0\n"), nil, nil
			}
			if name == "curl" {
				return []byte("#!/bin/sh\n"), nil, nil
			}
			if name == "env" {
				return nil, []byte("download error"), errors.New("exit 1")
			}
			t.Fatalf("unexpected fallback command %q on script failure", name)
			return nil, nil, nil
		}
		if _, err := mgr.SelfUpdateWithOptions(context.Background(), SelfUpdateOptions{CurrentVersion: "0.2.0"}); err == nil {
			t.Fatal("expected error when script install fails")
		}
	})

	t.Run("up to date short-circuits unless forced", func(t *testing.T) {
		ranSh := false
		runner := &fakeRunner{
			installed: map[string]string{"gh": "/usr/local/bin/gh"},
			fn: func(name string, _ []string) ([]byte, []byte, error) {
				if name == "gh" {
					return []byte("v0.3.0\n"), nil, nil
				}
				if name == "env" {
					ranSh = true
					return []byte("reinstalled\n"), nil, nil
				}
				return []byte("#!/bin/sh\n"), nil, nil
			},
		}
		mgr := NewManager(runner)
		mgr.SetDetectOptionsFn(func(ver string) DetectOptions {
			return DetectOptions{
				ExePath:        "/Users/alice/.local/bin/dispatch",
				ResolvedPath:   "/Users/alice/.local/bin/dispatch",
				HomeDir:        "/Users/alice",
				CurrentVersion: ver,
				DirWritable:    func(string) bool { return true },
				PathExists:     func(string) bool { return false },
			}
		})
		res, err := mgr.SelfUpdateWithOptions(context.Background(), SelfUpdateOptions{CurrentVersion: "v0.3.0"})
		if err != nil {
			t.Fatalf("SelfUpdate up-to-date failed: %v", err)
		}
		if res.Updated || res.UpdateAvail || ranSh {
			t.Fatalf("expected no-op when up to date, got res=%+v ranSh=%v", res, ranSh)
		}

		forced, err := mgr.SelfUpdateWithOptions(context.Background(), SelfUpdateOptions{CurrentVersion: "v0.3.0", Force: true})
		if err != nil {
			t.Fatalf("SelfUpdate --force failed: %v", err)
		}
		if !forced.Updated || !ranSh {
			t.Fatalf("expected --force to reinstall, got res=%+v ranSh=%v", forced, ranSh)
		}
	})
}

func TestFetchLatestReleaseRedirectFallback(t *testing.T) {
	runner := &fakeRunner{
		fn: func(name string, args []string) ([]byte, []byte, error) {
			if name == "curl" && len(args) > 0 && args[0] == "-fsSL" {
				return nil, []byte("rate limit exceeded"), errors.New("exit 22")
			}
			if name == "curl" && len(args) > 0 && args[0] == "-fsSI" {
				return []byte("https://github.com/Kareeme246/dispatch/releases/tag/v0.9.1\n"), nil, nil
			}
			return nil, nil, errors.New("unexpected")
		},
	}
	mgr := NewManager(runner)
	tag, url := mgr.FetchLatestRelease(context.Background())
	if tag != "v0.9.1" || url != "https://github.com/Kareeme246/dispatch/releases/tag/v0.9.1" {
		t.Fatalf("unexpected fallback release: tag=%q url=%q", tag, url)
	}
}

func TestUpdateCacheAndNotice(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "update-check.json")
	fetches := 0
	runner := &fakeRunner{
		installed: map[string]string{"gh": "/usr/local/bin/gh"},
		fn: func(name string, _ []string) ([]byte, []byte, error) {
			if name == "gh" {
				fetches++
				return []byte("v0.5.0\n"), nil, nil
			}
			return nil, nil, nil
		},
	}
	mgr := NewManager(runner)
	mgr.SetDetectOptionsFn(func(ver string) DetectOptions {
		return DetectOptions{
			ExePath:        "/opt/homebrew/bin/dispatch",
			ResolvedPath:   "/opt/homebrew/Cellar/dispatch/0.4.0/bin/dispatch",
			CurrentVersion: ver,
		}
	})

	notice := mgr.CheckUpdateCached(context.Background(), cachePath, "0.4.0", time.Hour, false)
	if notice == nil || !notice.UpdateAvail || notice.LatestVersion != "v0.5.0" || notice.UpdateCommand != HomebrewUpgradeCmd {
		t.Fatalf("unexpected first check notice: %+v", notice)
	}
	if fetches != 1 {
		t.Fatalf("expected 1 fetch, got %d", fetches)
	}

	notice2 := mgr.CheckUpdateCached(context.Background(), cachePath, "0.4.0", time.Hour, false)
	if notice2 == nil || fetches != 1 {
		t.Fatalf("expected cache hit with 1 total fetch, got fetches=%d notice=%+v", fetches, notice2)
	}

	cached := mgr.CachedUpdateNotice(cachePath, "0.4.0", true)
	if cached == nil || !cached.UpdateAvail || cached.InstallMethod != InstallMethodHomebrew {
		t.Fatalf("unexpected CachedUpdateNotice: %+v", cached)
	}
	if mgr.CachedUpdateNotice(cachePath, "0.4.0", false) != nil {
		t.Fatal("expected nil when update checks disabled")
	}
	if mgr.CachedUpdateNotice(cachePath, "0.4.0-dev", true) != nil {
		t.Fatal("expected nil for dev version")
	}
	if mgr.CachedUpdateNotice(cachePath, "0.5.0", true) != nil {
		t.Fatal("expected nil when already up to date")
	}

	if err := os.WriteFile(cachePath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadUpdateCache(cachePath); ok {
		t.Fatal("expected corrupt cache rejected")
	}
}
