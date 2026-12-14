package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeRunner struct {
	installed map[string]string
	calls     [][]string
	fn        func(name string, args []string) ([]byte, []byte, error)
}

func (f *fakeRunner) Run(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	if f.fn != nil {
		return f.fn(name, args)
	}
	return []byte("ok\n"), nil, nil
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	if p, ok := f.installed[file]; ok {
		return p, nil
	}
	return "", errors.New("not found")
}

func TestCheckInstallAndUpdateTools(t *testing.T) {
	runner := &fakeRunner{
		installed: map[string]string{
			"rex":       "/usr/local/bin/rex",
			"treehouse": "/usr/local/bin/treehouse",
		},
	}
	mgr := NewManager(runner)
	statuses := mgr.CheckAll()
	if len(statuses) != 6 {
		t.Fatalf("expected 6 tools in catalog, got %d", len(statuses))
	}
	var foundTreehouse, foundGhAxi bool
	for _, st := range statuses {
		if st.Name == "treehouse" && st.Installed && st.CanUpdate {
			foundTreehouse = true
		}
		if st.Name == "gh-axi" && !st.Installed && st.CanInstall {
			foundGhAxi = true
		}
	}
	if !foundTreehouse || !foundGhAxi {
		t.Fatalf("unexpected statuses: %+v", statuses)
	}

	res := mgr.Install(context.Background(), "gh-axi")
	if !res.OK || res.Action != "install" || !strings.Contains(res.Command, "npm install -g gh-axi") {
		t.Fatalf("unexpected install result: %+v", res)
	}

	rexRes := mgr.Install(context.Background(), "rex")
	if rexRes.OK || !strings.Contains(rexRes.Error, "superlogical.com/rex") {
		t.Fatalf("expected manual install error for rex, got %+v", rexRes)
	}

	updRes := mgr.Update(context.Background(), "treehouse")
	if !updRes.OK || updRes.Command != "treehouse update" {
		t.Fatalf("unexpected update result: %+v", updRes)
	}
}

func TestSelfUpdateCheckAndGoInstallFallback(t *testing.T) {
	runner := &fakeRunner{
		installed: map[string]string{
			"gh": "/opt/homebrew/bin/gh",
			"go": "/opt/homebrew/bin/go",
		},
		fn: func(name string, args []string) ([]byte, []byte, error) {
			if name == "gh" {
				return []byte("v0.2.0\n"), nil, nil
			}
			if name == "sh" {
				return nil, []byte("404"), errors.New("exit 1")
			}
			return []byte("installed\n"), nil, nil
		},
	}
	mgr := NewManager(runner)
	check, err := mgr.SelfUpdate(context.Background(), "0.1.0", true)
	if err != nil {
		t.Fatalf("SelfUpdate check failed: %v", err)
	}
	if !check.UpdateAvail || check.LatestVersion != "v0.2.0" || check.Updated {
		t.Fatalf("unexpected check result: %+v", check)
	}

	applied, err := mgr.SelfUpdate(context.Background(), "0.1.0", false)
	if err != nil {
		t.Fatalf("SelfUpdate apply failed: %v", err)
	}
	if !applied.Updated || applied.Method != "go-install" {
		t.Fatalf("expected go-install fallback, got %+v", applied)
	}
}
