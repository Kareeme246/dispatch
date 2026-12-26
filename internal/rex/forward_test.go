package rex

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/execx"
)

func TestStartForwardArgs(t *testing.T) {
	for _, tc := range []struct {
		opts ForwardOptions
		want []string
	}{
		{ForwardOptions{Target: "block:b1"}, []string{"forward", "open", "block:b1"}},
		{ForwardOptions{RexHost: "local", Target: "4388", URLOnly: true}, []string{"forward", "open", "--url-only", "4388"}},
		{ForwardOptions{RexHost: "worker1", SessionID: "session:s1", Target: "http://localhost:5173", URLOnly: true},
			[]string{"-S", "worker1", "forward", "open", "--url-only", "-s", "session:s1", "http://localhost:5173"}},
	} {
		runner := &fakeRunner{responses: []response{{stdout: []byte("http://127.0.0.1:4387\n")}}}
		fwd, err := NewClient(runner).StartForward(context.Background(), tc.opts)
		if err != nil {
			t.Fatal(err)
		}
		if fwd.URL != "http://127.0.0.1:4387" {
			t.Fatalf("url %q", fwd.URL)
		}
		if !reflect.DeepEqual(runner.calls[0].args, tc.want) {
			t.Fatalf("args %v, want %v", runner.calls[0].args, tc.want)
		}
	}
	if _, err := NewClient(&fakeRunner{}).StartForward(context.Background(), ForwardOptions{Target: "  "}); err == nil {
		t.Fatal("expected an error for an empty target")
	}
}

func fakeRexBinary(t *testing.T, script string) *Client {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rex")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Client{runner: execx.NewOSRunner(), binary: path}
}

func TestStartForwardOutlivesItsRequest(t *testing.T) {
	client := fakeRexBinary(t, "echo http://127.0.0.1:50971/x\nexec sleep 60\n")
	ctx, cancel := context.WithCancel(context.Background())
	fwd, err := client.StartForward(ctx, ForwardOptions{Target: "http://localhost:1/x", URLOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(50 * time.Millisecond)
	if fwd.URL != "http://127.0.0.1:50971/x" || !fwd.Alive() {
		t.Fatalf("forward ended with its request: %+v", fwd)
	}
	fwd.Close()
	if fwd.Alive() {
		t.Fatal("forward still alive after Close")
	}
}

func TestStartForwardReportsTheError(t *testing.T) {
	client := fakeRexBinary(t, "echo 'session target default is ambiguous' >&2\nexit 3\n")
	if _, err := client.StartForward(context.Background(), ForwardOptions{Target: "4387"}); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("got %v", err)
	}
}
