package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
)

func TestMirrorBoardURLShowsForwardedURLPerRun(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "rex.log")
	counterPath := filepath.Join(t.TempDir(), "rex.count")
	fakeRex := filepath.Join(binDir, "rex")
	script := `#!/bin/sh
echo "$*" >> "` + logPath + `"
if [ -f "` + counterPath + `" ]; then
  n=$(cat "` + counterPath + `")
else
  n=0
fi
n=$((n + 1))
echo "$n" > "` + counterPath + `"
case "$n" in
  1) echo "http://localhost:60330/session/a" ;;
  2) echo "http://localhost:61422/session/b" ;;
  *) echo "http://localhost:65000/unexpected" ;;
esac
trap 'exit 0' TERM INT
while :; do sleep 1; done
`
	if err := os.WriteFile(fakeRex, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, st, _, d := setupTestEnv(t, nil)
	d.rex = rex.NewClient(execx.NewOSRunner())
	defer d.closeForwards()

	const rawA = "http://127.0.0.1:4387/session/a"
	const rawB = "http://127.0.0.1:4387/session/b"
	const tailscaleC = "http://pro16.ts.net:54321/session/c"
	const wantA = "http://localhost:60330/session/a"
	const wantB = "http://localhost:61422/session/b"

	makeRun := func(id, owner, host, url string) model.Run {
		r := model.Run{
			ID:           id,
			Owner:        owner,
			AssignedHost: host,
			RexHost:      host,
			RexSessionID: "sess-" + host,
			RexBlockID:   "blk-" + id,
			Task:         model.TaskDesign,
			DesignHook:   "lavish-axi",
			Sandbox:      model.RunSandbox{Provider: "none"},
			Status:       model.RunWorking,
			ArtifactDir:  filepath.Join(t.TempDir(), id),
			Actions: []model.RunAction{
				{Kind: model.ActionOpenBoard, Label: "open board", Pending: true, URL: url},
			},
			CreatedAt: time.Now().UTC(),
			UpdatedAt: time.Now().UTC(),
		}
		if err := os.MkdirAll(r.ArtifactDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.ArtifactDir, "board-url.txt"), []byte(url+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		saved, err := st.CreateRun(r)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}

	runA := makeRun("run-a", "", "pro16", rawA)
	runB := makeRun("run-b", "", "mini", rawB)
	runC := makeRun("run-c", "", "pro16", tailscaleC)
	offlineMirror := makeRun("run-offline", "pro16", "pro16", rawA)

	ch := d.addSubscriber()
	defer d.removeSubscriber(ch)

	ctx := context.Background()
	resA, err := d.RunAction(ctx, ipc.RunActionParams{ID: runA.ID, Kind: model.ActionOpenBoard})
	if err != nil {
		t.Fatalf("open-board run-a: %v", err)
	}
	if resA.URL != wantA {
		t.Fatalf("open-board run-a URL = %q, want %q", resA.URL, wantA)
	}
	if act, ok := resA.Run.Action(model.ActionOpenBoard); !ok || act.URL != wantA {
		t.Fatalf("open-board resA.Run action = %+v, want URL %q", act, wantA)
	}

	// Second remote run on the same remote port 4387 gets its own ephemeral forwarded URL.
	resB, err := d.RunAction(ctx, ipc.RunActionParams{ID: runB.ID, Kind: model.ActionOpenBoard})
	if err != nil {
		t.Fatalf("open-board run-b: %v", err)
	}
	if resB.URL != wantB {
		t.Fatalf("open-board run-b URL = %q, want %q", resB.URL, wantB)
	}

	// Non-loopback Tailscale board URL is left untouched without creating a Rex forward.
	resC, err := d.RunAction(ctx, ipc.RunActionParams{ID: runC.ID, Kind: model.ActionOpenBoard})
	if err != nil {
		t.Fatalf("open-board run-c: %v", err)
	}
	if resC.URL != tailscaleC {
		t.Fatalf("open-board run-c URL = %q, want %q", resC.URL, tailscaleC)
	}

	// Stored mirror URLs remain raw remote loopback targets (so future opens reuse the same forward).
	storedA, err := st.GetRun(runA.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := syncedBoardURL(storedA); got != rawA {
		t.Fatalf("stored run-a board URL mutated to %q, want %q", got, rawA)
	}

	// shownBoardURL rewrites a copy without mutating the caller's Actions slice.
	shownA := d.shownBoardURL(storedA)
	if got := syncedBoardURL(shownA); got != wantA {
		t.Fatalf("shownBoardURL run-a = %q, want %q", got, wantA)
	}
	if got := syncedBoardURL(storedA); got != rawA {
		t.Fatalf("shownBoardURL mutated caller slice to %q", got)
	}

	// Calling open-board again hits the same forward key without starting another Rex forward.
	if resA2, err := d.RunAction(ctx, ipc.RunActionParams{ID: runA.ID, Kind: model.ActionOpenBoard}); err != nil || resA2.URL != wantA {
		t.Fatalf("repeat open-board run-a = %q err=%v, want %q", resA2.URL, err, wantA)
	}
	logRaw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(logRaw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 rex forward calls (one per remote loopback run), got %d:\n%s", len(lines), string(logRaw))
	}
	if !strings.Contains(lines[0], "/session/a") || !strings.Contains(lines[1], "/session/b") {
		t.Fatalf("unexpected rex forward args:\n%s", string(logRaw))
	}

	// Offline mirror link still clears actions (never shows a stale forwarded URL).
	offlineShown := d.shown(offlineMirror)
	if len(offlineShown.Actions) != 0 {
		t.Fatalf("expected offline mirror to clear actions, got %+v", offlineShown.Actions)
	}

	// Verify run.updated event carried the forwarded URL for run-a.
	sawRunA := false
	deadline := time.After(500 * time.Millisecond)
	for !sawRunA {
		select {
		case ev := <-ch:
			if ev.Type == "run.updated" && ev.Run != nil && ev.Run.ID == runA.ID {
				if got := syncedBoardURL(*ev.Run); got == wantA {
					sawRunA = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for run.updated with forwarded URL %q", wantA)
		}
	}

	// ForwardRun with empty target picks the board URL over the Rex block ID.
	fwdRes, err := d.ForwardRun(ctx, ipc.ForwardRunParams{ID: runA.ID})
	if err != nil {
		t.Fatalf("ForwardRun run-a: %v", err)
	}
	if fwdRes.Target != rawA || fwdRes.URL != wantA {
		t.Fatalf("ForwardRun run-a = %+v, want target=%q url=%q", fwdRes, rawA, wantA)
	}
}
