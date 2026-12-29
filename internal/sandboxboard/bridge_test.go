package sandboxboard

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/sandbox"
)

type fakeLavishRunner struct {
	mu      sync.Mutex
	handler func(ctx context.Context, env []string, stdin io.Reader, args ...string) (string, string, int, error)
	calls   [][]string
}

func (f *fakeLavishRunner) LookPath() (string, error) { return "/usr/local/bin/lavish-axi", nil }

func (f *fakeLavishRunner) Run(ctx context.Context, env []string, stdin io.Reader, args ...string) (string, string, int, error) {
	f.mu.Lock()
	f.calls = append(f.calls, append([]string(nil), args...))
	h := f.handler
	f.mu.Unlock()
	if h != nil {
		return h(ctx, env, stdin, args...)
	}
	return "", "", 0, nil
}

func TestBridgeValidationAndConfinement(t *testing.T) {
	hostArt := t.TempDir()
	const sandboxHome = "/home/agent"

	for _, bad := range []struct {
		name string
		args []string
		want string
	}{
		{"share blocked", []string{"share", "/home/agent/dispatch/run/artifacts/b.html"}, "third-party"},
		{"stop blocked", []string{"stop"}, "managed by dispatch"},
		{"server blocked", []string{"server"}, "managed by dispatch"},
		{"outside artifact dir", []string{"/home/agent/dispatch/repo/evil.html"}, "$DISPATCH_ARTIFACT_DIR"},
		{"traversal", []string{"/home/agent/dispatch/run/artifacts/../secret.html"}, "$DISPATCH_ARTIFACT_DIR"},
		{"non-html", []string{"/home/agent/dispatch/run/artifacts/notes.md"}, ".html or .htm"},
		{"hidden", []string{"/home/agent/dispatch/run/artifacts/.secret.html"}, "plain HTML"},
		{"unknown flag", []string{"/home/agent/dispatch/run/artifacts/b.html", "--state-dir", "/tmp"}, "unsupported flag"},
	} {
		t.Run(bad.name, func(t *testing.T) {
			_, err := validateCommand(bad.args, "/home/agent/dispatch/repo", "", sandboxHome, hostArt)
			if err == nil || !strings.Contains(err.Error(), bad.want) {
				t.Fatalf("args %v: got err=%v, want %q", bad.args, err, bad.want)
			}
		})
	}

	ok, err := validateCommand([]string{"board.html"}, "/home/agent/dispatch/run/artifacts", "", sandboxHome, hostArt)
	if err != nil {
		t.Fatal(err)
	}
	if ok.kind != "open" || ok.hostFile != filepath.Join(hostArt, "board.html") || !ok.needsSync {
		t.Fatalf("unexpected open parse: %+v", ok)
	}
	if len(ok.hostArgs) < 2 || ok.hostArgs[1] != "--no-open" {
		t.Fatalf("open must force --no-open: %v", ok.hostArgs)
	}
}

func TestBridgeEndToEndWithRealPythonShimAndNPXWrapper(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}

	sandboxRoot, err := os.MkdirTemp("/tmp", "dsp-sbxboard-*")
	if err != nil {
		t.Fatal(err)
	}
	if resolved, rerr := filepath.EvalSymlinks(sandboxRoot); rerr == nil {
		sandboxRoot = resolved
	}
	t.Cleanup(func() { _ = os.RemoveAll(sandboxRoot) })

	hostArt := t.TempDir()
	stateDir := t.TempDir()
	sandboxArt := filepath.Join(sandboxRoot, "dispatch", "run", "artifacts")
	sandboxBin := filepath.Join(sandboxRoot, "dispatch", "run", "bin")
	if err := os.MkdirAll(sandboxArt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sandboxBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sandboxArt, "board.html"), []byte("<!doctype html><h1>hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sandboxRoot, "dispatch", "run", "lavish-bridge.py"), []byte(BridgeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sandboxBin, "lavish-axi"), []byte(ShimScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sandboxBin, "npx"), []byte(NPXWrapperScript), 0o755); err != nil {
		t.Fatal(err)
	}

	attachDir := filepath.Join(stateDir, "attachments")
	if err := os.MkdirAll(attachDir, 0o755); err != nil {
		t.Fatal(err)
	}
	attachPath := filepath.Join(attachDir, "note.png")
	if err := os.WriteFile(attachPath, []byte("fakepng"), 0o644); err != nil {
		t.Fatal(err)
	}

	var gotReplyStdin string
	pollStarted := make(chan struct{}, 1)
	pollCancelled := make(chan struct{}, 1)

	fake := &fakeLavishRunner{
		handler: func(ctx context.Context, env []string, stdin io.Reader, args ...string) (string, string, int, error) {
			var upstreamPort string
			for _, kv := range env {
				if v, ok := strings.CutPrefix(kv, "LAVISH_AXI_PORT="); ok {
					upstreamPort = v
				}
			}
			switch {
			case len(args) > 0 && args[0] == "poll":
				if len(args) >= 4 && args[2] == "--agent-reply-file" {
					raw, _ := io.ReadAll(stdin)
					gotReplyStdin = string(raw)
					return "file: " + args[1] + "\nattachment: " + attachPath + "\n", "", 0, nil
				}
				select {
				case pollStarted <- struct{}{}:
				default:
				}
				<-ctx.Done()
				select {
				case pollCancelled <- struct{}{}:
				default:
				}
				return "", "", 130, ctx.Err()
			case len(args) > 0 && strings.HasSuffix(args[0], "board.html"):
				return "url: http://127.0.0.1:" + upstreamPort + "/session/s42\nfile: " + args[0] + "\n", "", 0, nil
			default:
				return "help ok\n", "", 0, nil
			}
		},
	}

	mgr := NewManager(Options{
		StateDir: stateDir,
		Runner:   fake,
		DetectTailscale: func(context.Context) (TailscaleNet, bool) {
			return TailscaleNet{}, false
		},
	})
	if err := mgr.EnsureStarted(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()

	sockPath := filepath.Join(sandboxRoot, "dispatch", "run", "lavish.sock")
	bridgeCtx, cancelBridge := context.WithCancel(context.Background())
	defer cancelBridge()

	pyCmd := exec.CommandContext(bridgeCtx, "python3", "-u", filepath.Join(sandboxRoot, "dispatch", "run", "lavish-bridge.py"), sockPath)
	pyIn, err := pyCmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	pyOut, err := pyCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := pyCmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancelBridge()
		_ = pyCmd.Wait()
	}()

	var gotBoardURL string
	var copiedIn map[string]sandbox.File
	bridgeDone := make(chan error, 1)
	go func() {
		rw := struct {
			io.Reader
			io.Writer
		}{Reader: pyOut, Writer: pyIn}
		bridgeDone <- RunBridge(bridgeCtx, rw, BridgeConfig{
			Manager:     mgr,
			SandboxHome: sandboxRoot,
			ArtifactDir: hostArt,
			SyncArtifacts: func(context.Context) error {
				raw, err := os.ReadFile(filepath.Join(sandboxArt, "board.html"))
				if err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(hostArt, "board.html"), raw, 0o644)
			},
			CopyIn: func(_ context.Context, files map[string]sandbox.File) error {
				copiedIn = files
				return nil
			},
			OnBoardURL: func(_ context.Context, u string) {
				gotBoardURL = u
			},
		})
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := net.Dial("unix", sockPath); err == nil {
			_ = conn.Close()
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	runShim := func(bin string, args ...string) (string, error) {
		cmd := exec.Command(filepath.Join(sandboxBin, bin), args...)
		cmd.Env = append(os.Environ(), "HOME="+sandboxRoot, "PATH="+sandboxBin+":"+os.Getenv("PATH"))
		cmd.Dir = sandboxArt
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	out, err := runShim("npx", "-y", "lavish-axi", filepath.Join(sandboxArt, "board.html"))
	if err != nil {
		t.Fatalf("npx lavish-axi open failed: %v\n%s", err, out)
	}
	wantURL := mgr.PublicOrigin() + "/session/s42"
	if !strings.Contains(out, wantURL) {
		t.Fatalf("expected rewritten proxy URL %q in output:\n%s", wantURL, out)
	}
	if strings.Contains(out, hostArt) {
		t.Fatalf("host artifact path leaked into sandbox output:\n%s", out)
	}
	if gotBoardURL != wantURL {
		t.Fatalf("OnBoardURL got %q, want %q", gotBoardURL, wantURL)
	}

	replyFile := filepath.Join(sandboxRoot, "reply.md")
	if err := os.WriteFile(replyFile, []byte("Updated the layout."), 0o644); err != nil {
		t.Fatal(err)
	}
	pollOut, err := runShim("lavish-axi", "poll", "board.html", "--agent-reply-file", replyFile)
	if err != nil {
		t.Fatalf("poll with reply file failed: %v\n%s", err, pollOut)
	}
	if gotReplyStdin != "Updated the layout." {
		t.Fatalf("reply stdin = %q", gotReplyStdin)
	}
	if len(copiedIn) != 1 {
		t.Fatalf("expected 1 forwarded attachment, got %d", len(copiedIn))
	}
	if strings.Contains(pollOut, stateDir) {
		t.Fatalf("host state dir leaked into poll output:\n%s", pollOut)
	}
	if !strings.Contains(pollOut, filepath.Join(sandboxRoot, "dispatch", "run", "lavish-inbox")) {
		t.Fatalf("expected rewritten sandbox inbox path in poll output:\n%s", pollOut)
	}

	cancelCmd := exec.Command(filepath.Join(sandboxBin, "lavish-axi"), "poll", "board.html")
	cancelCmd.Env = append(os.Environ(), "HOME="+sandboxRoot, "PATH="+sandboxBin+":"+os.Getenv("PATH"))
	cancelCmd.Dir = sandboxArt
	if err := cancelCmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pollStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("blocking poll never started on host")
	}
	_ = cancelCmd.Process.Signal(os.Interrupt)
	_ = cancelCmd.Wait()
	select {
	case <-pollCancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("host poll was not cancelled when sandbox shim exited")
	}

	cancelBridge()
	_ = pyIn.Close()
	if err := <-bridgeDone; err != nil {
		t.Fatalf("bridge: %v", err)
	}
}

func TestForwardStateFilesSymlinkWrappersOrderingAndChunking(t *testing.T) {
	root := t.TempDir()
	realState := filepath.Join(root, "actual-lavish-storage")
	linkState := filepath.Join(root, "link-dir")
	if err := os.MkdirAll(filepath.Join(realState, "shots"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realState, linkState); err != nil {
		t.Fatal(err)
	}
	resolvedState, err := filepath.EvalSymlinks(realState)
	if err != nil {
		t.Fatal(err)
	}

	shortFile := filepath.Join(resolvedState, "shots", "a.png")
	longFile := filepath.Join(resolvedState, "shots", "a.png.full.png")
	chunkA := filepath.Join(resolvedState, "shots", "big1.bin")
	chunkB := filepath.Join(resolvedState, "shots", "big2.bin")
	tooBig := filepath.Join(resolvedState, "shots", "huge.bin")

	if err := os.WriteFile(shortFile, []byte("short"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(longFile, []byte("long"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chunkA, bytes.Repeat([]byte("A"), 1200<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chunkB, bytes.Repeat([]byte("B"), 1200<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tooBig, bytes.Repeat([]byte("X"), sandbox.MaxFilesIn+1), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout := strings.Join([]string{
		"wrapped: (" + shortFile + ")",
		"backtick: `" + longFile + "`",
		"chunk1: [" + chunkA + "]",
		"chunk2: {" + chunkB + "}",
		"oversized: " + tooBig,
	}, "\n")

	var batches int
	copied := map[string]int{}
	out := forwardStateFiles(context.Background(), stdout, linkState, "/home/agent", func(_ context.Context, files map[string]sandbox.File) error {
		batches++
		if _, err := sandbox.Pack(files); err != nil {
			t.Errorf("batch %d exceeded sandbox.Pack limit: %v", batches, err)
			return err
		}
		for name, f := range files {
			copied[name] = len(f.Data)
		}
		return nil
	})

	if batches < 2 {
		t.Fatalf("expected multi-batch copyIn for >2 MiB total attachments, got %d batch(es)", batches)
	}
	if len(copied) != 4 {
		t.Fatalf("expected 4 valid attachments copied (skipping oversized), got %d: %v", len(copied), copied)
	}
	for _, leaked := range []string{shortFile, longFile, chunkA, chunkB} {
		if strings.Contains(out, leaked) {
			t.Fatalf("path %q was not rewritten in:\n%s", leaked, out)
		}
	}
	if !strings.Contains(out, tooBig) {
		t.Fatalf("oversized attachment should not be rewritten by forwardStateFiles:\n%s", out)
	}
	if strings.Contains(out, ".full.png") && strings.Contains(out, "-a.png.full.png") {
		if strings.Count(out, "-a.png.full.png") != 1 {
			t.Fatalf("expected clean rewrite for longer prefix-overlapping path:\n%s", out)
		}
	}
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], "wrapped: (/home/agent/dispatch/run/lavish-inbox/") || !strings.HasSuffix(lines[0], "-a.png)") {
		t.Fatalf("left/right parens wrapper corrupted: %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "backtick: `/home/agent/dispatch/run/lavish-inbox/") || !strings.HasSuffix(lines[1], "-a.png.full.png`") {
		t.Fatalf("prefix-overlapping path corrupted: %q", lines[1])
	}
}

func TestForwardStateFilesExtractsMarkdownAndKeyValuePaths(t *testing.T) {
	tmpRoot, err := os.MkdirTemp("/tmp", "dsp-fwd-md-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpRoot) })
	stateDir := filepath.Join(tmpRoot, "state")
	if err := os.MkdirAll(filepath.Join(stateDir, "attachments"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedState, err := filepath.EvalSymlinks(stateDir)
	if err != nil {
		t.Fatal(err)
	}

	mdImg := filepath.Join(resolvedState, "attachments", "shot.png")
	mdLink := filepath.Join(resolvedState, "attachments", "spec.png")
	kvFile := filepath.Join(resolvedState, "attachments", "note.png")
	toonFile := filepath.Join(resolvedState, "attachments", "ebf4f635.png")
	for _, p := range []string{mdImg, mdLink, kvFile, toonFile} {
		if err := os.WriteFile(p, []byte("imgdata"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	stdout := strings.Join([]string{
		"![shot](" + mdImg + ")",
		"[spec](" + mdLink + ").",
		"file=" + kvFile,
		"      ebf4f635.png,image," + toonFile + ",image/png,67,1,1",
	}, "\n")

	copied := map[string]bool{}
	out := forwardStateFiles(context.Background(), stdout, stateDir, "/home/agent", func(_ context.Context, files map[string]sandbox.File) error {
		for name := range files {
			copied[name] = true
		}
		return nil
	})

	if len(copied) != 4 {
		t.Fatalf("expected 4 forwarded attachments, got %d: %v", len(copied), copied)
	}
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], "![shot](/home/agent/dispatch/run/lavish-inbox/") || !strings.HasSuffix(lines[0], "-shot.png)") {
		t.Fatalf("markdown image not rewritten cleanly: %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "[spec](/home/agent/dispatch/run/lavish-inbox/") || !strings.HasSuffix(lines[1], "-spec.png).") {
		t.Fatalf("markdown link not rewritten cleanly: %q", lines[1])
	}
	if !strings.HasPrefix(lines[2], "file=/home/agent/dispatch/run/lavish-inbox/") || !strings.HasSuffix(lines[2], "-note.png") {
		t.Fatalf("key=value path not rewritten cleanly: %q", lines[2])
	}
	if !strings.Contains(lines[3], "ebf4f635.png,image,/home/agent/dispatch/run/lavish-inbox/") || !strings.HasSuffix(lines[3], "-ebf4f635.png,image/png,67,1,1") {
		t.Fatalf("toon csv attachment not rewritten cleanly: %q", lines[3])
	}
}

func TestBridgeScriptDoesNotUnlinkReplacementSocket(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	tmpRoot, err := os.MkdirTemp("/tmp", "dsp-sock-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpRoot) })

	scriptPath := filepath.Join(tmpRoot, "lavish-bridge.py")
	sockPath := filepath.Join(tmpRoot, "lavish.sock")
	if err := os.WriteFile(scriptPath, []byte(BridgeScript), 0o755); err != nil {
		t.Fatal(err)
	}

	startBridge := func() (*exec.Cmd, io.WriteCloser) {
		cmd := exec.Command("python3", "-u", scriptPath, sockPath)
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd, in
	}

	waitSocket := func(prev os.FileInfo) os.FileInfo {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			info, err := os.Lstat(sockPath)
			if err == nil && (prev == nil || !os.SameFile(prev, info)) {
				if conn, derr := net.Dial("unix", sockPath); derr == nil {
					_ = conn.Close()
					return info
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("timed out waiting for bridge unix socket")
		return nil
	}

	cmd1, in1 := startBridge()
	defer func() {
		_ = in1.Close()
		_ = cmd1.Wait()
	}()
	info1 := waitSocket(nil)

	cmd2, in2 := startBridge()
	defer func() {
		_ = in2.Close()
		_ = cmd2.Wait()
	}()
	info2 := waitSocket(info1)

	_ = in1.Close()
	if err := cmd1.Wait(); err != nil {
		t.Fatalf("first bridge exited with error: %v", err)
	}

	cur, err := os.Lstat(sockPath)
	if err != nil {
		t.Fatalf("first bridge unlinked replacement socket: %v", err)
	}
	if !os.SameFile(info2, cur) {
		t.Fatal("socket inode changed unexpectedly after first bridge exited")
	}
	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("replacement socket not connectable after first bridge exited: %v", err)
	}
	_ = conn.Close()

	_ = in2.Close()
	if err := cmd2.Wait(); err != nil {
		t.Fatalf("second bridge exited with error: %v", err)
	}
	if _, err := os.Lstat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("expected active bridge to unlink its own socket on clean exit, stat err=%v", err)
	}
}
