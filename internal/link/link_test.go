package link

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/execx"
)

func TestSSHTunnelReportsWhySSHFailed(t *testing.T) {
	bin, base := t.TempDir(), t.TempDir()
	script := "#!/bin/sh\necho \"$@\" > " + filepath.Join(base, "args") + "\necho 'Warning: added a host key' >&2\necho 'Permission denied (publickey).' >&2\nexit 255\n"
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	_, err := SSH{Runner: execx.NewOSRunner(), BaseDir: base}.Open(context.Background(), Target{Alias: "server1", SSH: "server1.local", Socket: "/home/me/.dispatch/daemon.sock"})
	if err == nil || err.Error() != "Permission denied (publickey)." {
		t.Fatalf("expected ssh's own message, got %v", err)
	}
	args, _ := os.ReadFile(filepath.Join(base, "args"))
	for _, want := range []string{"-N", SocketPath(base, "server1") + ":/home/me/.dispatch/daemon.sock", "BatchMode=yes", "ExitOnForwardFailure=yes", "StreamLocalBindUnlink=yes", "ServerAliveInterval=15", "ServerAliveCountMax=2", "server1.local"} {
		if !slices.Contains(strings.Fields(string(args)), want) {
			t.Fatalf("ssh was not given %q: %s", want, args)
		}
	}
	if len(SocketPath("/Users/someone-with-a-long-name/.dispatch", "server1")) > 100 {
		t.Fatal("socket path too long for macOS")
	}
}

func TestBackoffGrowsToAMinute(t *testing.T) {
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, time.Minute, time.Minute}
	for failures, d := range want {
		if got := backoff(failures); got != d {
			t.Fatalf("backoff(%d) = %s, want %s", failures, got, d)
		}
	}
}
