package service

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type recorder struct {
	calls []string
	fail  map[string]string
	path  string
}

func (r *recorder) LookPath(file string) (string, error) { return "/bin/" + file, nil }

func (r *recorder) Run(_ context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
	call := name + " " + strings.Join(args, " ")
	r.calls = append(r.calls, call)
	if strings.Contains(call, pathMarker) {
		return []byte("Welcome\n" + pathMarker + r.path + "\n"), nil, nil
	}
	for part, msg := range r.fail {
		if strings.Contains(call, part) {
			return nil, []byte(msg), errors.New("exit 1")
		}
	}
	return nil, nil, nil
}

func (r *recorder) saw(part string) bool {
	return strings.Contains(strings.Join(r.calls, "\n"), part)
}

func TestLoginPathKeepsTheShellsOrderWithoutRepeats(t *testing.T) {
	r := &recorder{path: "/home/me/.nvm/bin:/usr/bin:relative:/home/me/.nvm/bin"}
	got := LoginPath(context.Background(), r, "/home/me", "/bin/zsh")
	if !strings.HasPrefix(got, "/home/me/.local/bin:/home/me/.nvm/bin:/usr/bin:") || strings.Contains(got, "relative") || strings.Count(got, "/usr/bin") != 1 {
		t.Fatalf("unexpected path %s", got)
	}
}

func TestLaunchdServiceFallsBackToTheUserDomain(t *testing.T) {
	r := &recorder{fail: map[string]string{"bootstrap gui/501": "Domain does not support specified action"}}
	home := t.TempDir()
	svc := Service{Runner: r, OS: "darwin", Home: home, UID: 501, Binary: "/home/a & b/dispatch", BaseDir: "/home/a & b/.dispatch", Path: "/usr/bin:/bin"}
	if _, err := svc.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !r.saw("launchctl bootstrap user/501") {
		t.Fatalf("expected the fallback, got %v", r.calls)
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
	content, err := os.ReadFile(plist)
	if err != nil {
		t.Fatal(err)
	}
	for decoder := xml.NewDecoder(strings.NewReader(string(content))); ; {
		if _, err := decoder.Token(); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("invalid plist: %v\n%s", err, content)
		}
	}
	for _, want := range []string{"a &amp; b/dispatch", "<string>--foreground</string>", "AbandonProcessGroup", "/usr/bin:/bin"} {
		if !strings.Contains(string(content), want) {
			t.Fatalf("plist misses %q:\n%s", want, content)
		}
	}
	if err := svc.Uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(plist); !os.IsNotExist(err) || !r.saw("launchctl bootout user/501") {
		t.Fatalf("service left behind: %v %v", err, r.calls)
	}
}

func TestSystemdServiceKeepsAgentsAliveOnRestart(t *testing.T) {
	r := &recorder{fail: map[string]string{"enable-linger": "Access denied"}}
	home := t.TempDir()
	svc := Service{Runner: r, OS: "linux", Home: home, UID: 1000, Binary: "/home/me/.local/bin/dispatch", BaseDir: "/home/me/.dispatch", Path: "/opt/50%/bin:/usr/bin"}
	warnings, err := svc.Start(context.Background())
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "Access denied") {
		t.Fatalf("unexpected result %v %v", warnings, err)
	}
	unit, _ := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", systemdUnit))
	for _, want := range []string{"KillMode=process", "Restart=on-failure", `ExecStart="/home/me/.local/bin/dispatch" daemon start --foreground`, "/opt/50%%/bin"} {
		if !strings.Contains(string(unit), want) {
			t.Fatalf("unit misses %q:\n%s", want, unit)
		}
	}
	if !r.saw("XDG_RUNTIME_DIR=/run/user/1000 systemctl --user restart dispatch.service") {
		t.Fatalf("not restarted: %v", r.calls)
	}
}
