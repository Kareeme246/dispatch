package sandboxboard

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProxyEnforcesStrictCSPAndBlocksDangerousRoutes(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/session/abc123":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<!doctype html><iframe id="artifact" sandbox="allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads" src="/artifact/abc123/index.html"></iframe><button id="shareArtifact" type="button">Publish</button>`)
		case "/artifact/abc123/index.html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-popups")
			_, _ = io.WriteString(w, `<!doctype html><p>board</p>`)
		case "/api/abc123/export":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<!doctype html><p>exported</p>`)
		case "/api/abc123/prompts":
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "upstream:"+r.URL.Path)
		}
	}))
	defer upstream.Close()

	mgr := NewManager(Options{
		StateDir:    t.TempDir(),
		UpstreamURL: upstream.URL,
		DetectTailscale: func(context.Context) (TailscaleNet, bool) {
			return TailscaleNet{}, false
		},
	})
	if err := mgr.EnsureStarted(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()

	origin := mgr.PublicOrigin()
	client := &http.Client{}

	resp, err := client.Get(origin + "/artifact/abc123/index.html")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	csp := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{
		"sandbox allow-scripts allow-forms;",
		"default-src 'none'",
		"connect-src 'none'",
		"form-action 'none'",
		"frame-src 'none'",
		"object-src 'none'",
		"base-uri 'none'",
		origin + "/sdk.js",
		origin + "/artifact/abc123/",
	} {
		if !strings.Contains(csp, want) {
			t.Fatalf("artifact CSP missing %q:\n%s", want, csp)
		}
	}
	for _, forbid := range []string{"allow-popups", "allow-same-origin", "allow-downloads"} {
		if strings.Contains(csp, forbid) {
			t.Fatalf("artifact CSP must not contain %q:\n%s", forbid, csp)
		}
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header: %q", resp.Header.Get("X-Content-Type-Options"))
	}

	chromeResp, err := client.Get(origin + "/session/abc123")
	if err != nil {
		t.Fatal(err)
	}
	chromeBody, _ := io.ReadAll(chromeResp.Body)
	_ = chromeResp.Body.Close()
	if !strings.Contains(string(chromeBody), `sandbox="allow-scripts allow-forms"`) {
		t.Fatalf("chrome iframe sandbox was not tightened:\n%s", chromeBody)
	}
	if strings.Contains(string(chromeBody), "allow-popups") {
		t.Fatalf("chrome iframe still allows popups:\n%s", chromeBody)
	}
	if !strings.Contains(string(chromeBody), `id="shareArtifact" type="button" hidden>`) {
		t.Fatalf("share button was not hidden:\n%s", chromeBody)
	}

	exportResp, err := client.Get(origin + "/api/abc123/export")
	if err != nil {
		t.Fatal(err)
	}
	_ = exportResp.Body.Close()
	if got := exportResp.Header.Get("Content-Security-Policy"); !strings.Contains(got, "connect-src 'none'") {
		t.Fatalf("export CSP not strict: %q", got)
	}

	for _, blocked := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/shutdown"},
		{http.MethodPost, "/api/sessions"},
		{http.MethodGet, "/api/poll"},
		{http.MethodPost, "/api/end"},
		{http.MethodPost, "/api/abc123/share"},
	} {
		req, _ := http.NewRequest(blocked.method, origin+blocked.path, nil)
		req.Header.Set("Origin", origin)
		r, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s returned %d, want 403", blocked.method, blocked.path, r.StatusCode)
		}
	}

	evilHostReq, _ := http.NewRequest(http.MethodGet, origin+"/session/abc123", nil)
	evilHostReq.Host = "evil.example:4387"
	evilHostResp, err := client.Do(evilHostReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = evilHostResp.Body.Close()
	if evilHostResp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign Host returned %d, want 403", evilHostResp.StatusCode)
	}

	injectedHostReq, _ := http.NewRequest(http.MethodGet, origin+"/artifact/abc123/index.html", nil)
	injectedHostReq.Host = "127.0.0.1:4387;script-src"
	injectedHostResp, err := client.Do(injectedHostReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = injectedHostResp.Body.Close()
	if injectedHostResp.StatusCode != http.StatusForbidden {
		t.Fatalf("injected Host port returned %d, want 403", injectedHostResp.StatusCode)
	}

	evilOriginReq, _ := http.NewRequest(http.MethodPost, origin+"/api/abc123/prompts", strings.NewReader(`{}`))
	evilOriginReq.Header.Set("Origin", "https://evil.example")
	evilOriginResp, err := client.Do(evilOriginReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = evilOriginResp.Body.Close()
	if evilOriginResp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign Origin returned %d, want 403", evilOriginResp.StatusCode)
	}

	noOriginPost, _ := http.NewRequest(http.MethodPost, origin+"/api/abc123/prompts", strings.NewReader(`{}`))
	noOriginResp, err := client.Do(noOriginPost)
	if err != nil {
		t.Fatal(err)
	}
	_ = noOriginResp.Body.Close()
	if noOriginResp.StatusCode != http.StatusForbidden {
		t.Fatalf("mutating POST without Origin or Referer returned %d, want 403", noOriginResp.StatusCode)
	}

	userInfoOriginReq, _ := http.NewRequest(http.MethodPost, origin+"/api/abc123/prompts", strings.NewReader(`{}`))
	userInfoOriginReq.Header.Set("Origin", strings.Replace(origin, "http://", "http://evil@", 1))
	userInfoOriginResp, err := client.Do(userInfoOriginReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = userInfoOriginResp.Body.Close()
	if userInfoOriginResp.StatusCode != http.StatusForbidden {
		t.Fatalf("userinfo Origin returned %d, want 403", userInfoOriginResp.StatusCode)
	}

	userInfoRefReq, _ := http.NewRequest(http.MethodPost, origin+"/api/abc123/prompts", strings.NewReader(`{}`))
	userInfoRefReq.Header.Set("Referer", strings.Replace(origin, "http://", "http://evil@", 1)+"/session/abc123")
	userInfoRefResp, err := client.Do(userInfoRefReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = userInfoRefResp.Body.Close()
	if userInfoRefResp.StatusCode != http.StatusForbidden {
		t.Fatalf("userinfo Referer returned %d, want 403", userInfoRefResp.StatusCode)
	}

	goodRefReq, _ := http.NewRequest(http.MethodPost, origin+"/api/abc123/prompts", strings.NewReader(`{}`))
	goodRefReq.Header.Set("Referer", origin+"/session/abc123")
	goodRefResp, err := client.Do(goodRefReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = goodRefResp.Body.Close()
	if goodRefResp.StatusCode != http.StatusOK {
		t.Fatalf("same-origin Referer POST returned %d, want 200", goodRefResp.StatusCode)
	}

	goodPromptReq, _ := http.NewRequest(http.MethodPost, origin+"/api/abc123/prompts", strings.NewReader(`{}`))
	goodPromptReq.Header.Set("Origin", origin)
	goodPromptResp, err := client.Do(goodPromptReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = goodPromptResp.Body.Close()
	if goodPromptResp.StatusCode != http.StatusOK {
		t.Fatalf("same-origin prompt POST returned %d, want 200", goodPromptResp.StatusCode)
	}
}

func TestAllowedHostValidatesPortsAndIPv6Brackets(t *testing.T) {
	extra := []string{"100.88.12.34", "pro16.tailnet.ts.net"}
	for _, ok := range []string{
		"127.0.0.1",
		"127.0.0.1:4387",
		"localhost",
		"localhost:8080",
		"[::1]",
		"[::1]:4387",
		"100.88.12.34:4387",
		"pro16.tailnet.ts.net:4387",
	} {
		if !AllowedHost(ok, extra) {
			t.Fatalf("expected AllowedHost(%q) = true", ok)
		}
	}
	for _, bad := range []string{
		"",
		"127.0.0.1:4387;script-src",
		"127.0.0.1:0",
		"127.0.0.1:65536",
		"127.0.0.1:04387",
		"127.0.0.1:",
		"127.0.0.1:abc",
		"[localhost]",
		"[localhost]:4387",
		"[127.0.0.1]",
		"[127.0.0.1]:4387",
		"::1",
		"evil@127.0.0.1:4387",
	} {
		if AllowedHost(bad, extra) {
			t.Fatalf("expected AllowedHost(%q) = false", bad)
		}
	}
}

func TestEnsureStartedStopsStaleUpstreamServer(t *testing.T) {
	stateDir := t.TempDir()
	var stopCalls int
	var stopStateDir string
	var stopHadPort bool
	fake := &fakeLavishRunner{
		handler: func(_ context.Context, env []string, _ io.Reader, args ...string) (string, string, int, error) {
			if slices.Equal(args, []string{"stop"}) {
				stopCalls++
				for _, kv := range env {
					if v, ok := strings.CutPrefix(kv, "LAVISH_AXI_STATE_DIR="); ok {
						stopStateDir = v
					}
					if strings.HasPrefix(kv, "LAVISH_AXI_PORT=") {
						stopHadPort = true
					}
				}
			}
			return "", "", 0, nil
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
	if stopCalls != 1 || stopStateDir != stateDir || stopHadPort {
		t.Fatalf("EnsureStarted stop call: count=%d stateDir=%q hadPort=%v", stopCalls, stopStateDir, stopHadPort)
	}
	if err := mgr.Close(); err != nil {
		t.Fatal(err)
	}
	if stopCalls != 2 {
		t.Fatalf("expected Close to issue second stop, got %d", stopCalls)
	}
}

func TestRedactHostPathsReplacesResolvedBeforeShorterAlias(t *testing.T) {
	root := t.TempDir()
	realArt := filepath.Join(root, "artifacts-real")
	linkArt := filepath.Join(root, "artifacts")
	realState := filepath.Join(root, "state-real")
	linkState := filepath.Join(root, "state")
	if err := os.MkdirAll(realArt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(realState, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realArt, linkArt); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realState, linkState); err != nil {
		t.Fatal(err)
	}
	resolvedArt, err := filepath.EvalSymlinks(linkArt)
	if err != nil {
		t.Fatal(err)
	}
	resolvedState, err := filepath.EvalSymlinks(linkState)
	if err != nil {
		t.Fatal(err)
	}

	in := "board: " + filepath.Join(resolvedArt, "board.html") + "\nimg: " + filepath.Join(resolvedState, "a.png")
	got := redactHostPaths(in, linkArt, "/home/agent/dispatch/run/artifacts", linkState, "/home/agent/dispatch/run/lavish-inbox")
	want := "board: /home/agent/dispatch/run/artifacts/board.html\nimg: /home/agent/dispatch/run/lavish-inbox/a.png"
	if got != want {
		t.Fatalf("redactHostPaths:\ngot:  %q\nwant: %q", got, want)
	}

	tmpDir, err := os.MkdirTemp("/tmp", "dsp-redact-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })
	tmpArt := filepath.Join(tmpDir, "artifacts")
	if err := os.MkdirAll(tmpArt, 0o755); err != nil {
		t.Fatal(err)
	}
	if resolvedTmp, err := filepath.EvalSymlinks(tmpArt); err == nil && resolvedTmp != tmpArt {
		gotTmp := redactHostPaths(filepath.Join(resolvedTmp, "board.html"), tmpArt, "/home/agent/dispatch/run/artifacts", "", "")
		if gotTmp != "/home/agent/dispatch/run/artifacts/board.html" {
			t.Fatalf("symlink suffix leak: got %q", gotTmp)
		}
	}
}

func TestParseTailscaleStatus(t *testing.T) {
	raw := []byte(`{
		"BackendState": "Running",
		"CurrentTailnet": {"MagicDNSEnabled": true},
		"Self": {
			"TailscaleIPs": ["fd7a:115c:a1e0::1", "100.88.12.34"],
			"DNSName": "pro16.tailnet.ts.net."
		}
	}`)
	got, ok := parseTailscaleStatus(raw)
	if !ok || got.IPv4 != "100.88.12.34" || got.DNSName != "pro16.tailnet.ts.net" {
		t.Fatalf("unexpected tailscale parse: %+v ok=%v", got, ok)
	}
	stopped := []byte(`{"BackendState": "Stopped", "Self": {"TailscaleIPs": ["100.88.12.34"]}}`)
	if _, ok := parseTailscaleStatus(stopped); ok {
		t.Fatal("expected stopped tailscale to return false")
	}
}

func TestOSLavishRunnerReportsContextCancelAndTimeout(t *testing.T) {
	binDir := t.TempDir()
	script := "#!/bin/sh\nif [ \"${1:-}\" = \"fail\" ]; then\n  exit 7\nfi\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(binDir, "lavish-axi"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	runner := osLavishRunner{}

	cancelCtx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(60*time.Millisecond, cancel)
	_, _, code, err := runner.Run(cancelCtx, os.Environ(), nil, "poll")
	if code != 130 || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: code=%d err=%v, want code=130 context.Canceled", code, err)
	}

	timeoutCtx, timeoutCancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer timeoutCancel()
	_, _, code, err = runner.Run(timeoutCtx, os.Environ(), nil, "open")
	if code != 130 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: code=%d err=%v, want code=130 context.DeadlineExceeded", code, err)
	}

	_, _, code, err = runner.Run(context.Background(), os.Environ(), nil, "fail")
	if code != 7 || err != nil {
		t.Fatalf("non-zero exit: code=%d err=%v, want code=7 err=nil", code, err)
	}
}

func TestCloseStopsUpstreamWithFreshContextWhileSSEOpen(t *testing.T) {
	sseStarted := make(chan struct{})
	stopUpstream := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/events/") {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			close(sseStarted)
			select {
			case <-stopUpstream:
			case <-r.Context().Done():
			}
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	var stopCtxErr error
	var stopCalled bool
	runner := &fakeLavishRunner{
		handler: func(ctx context.Context, _ []string, _ io.Reader, args ...string) (string, string, int, error) {
			if len(args) > 0 && args[0] == "stop" {
				stopCalled = true
				stopCtxErr = ctx.Err()
				select {
				case <-stopUpstream:
				default:
					close(stopUpstream)
				}
			}
			return "", "", 0, nil
		},
	}

	mgr := NewManager(Options{
		StateDir:        t.TempDir(),
		Runner:          runner,
		UpstreamURL:     upstream.URL,
		DetectTailscale: func(context.Context) (TailscaleNet, bool) { return TailscaleNet{}, false },
	})
	if err := mgr.EnsureStarted(context.Background()); err != nil {
		t.Fatal(err)
	}
	mgr.mu.Lock()
	mgr.ownUpstream = true
	mgr.mu.Unlock()

	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	req, err := http.NewRequestWithContext(sseCtx, http.MethodGet, mgr.PublicOrigin()+"/events/abc123", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	<-sseStarted

	start := time.Now()
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close with open SSE failed: %v", err)
	}
	if !stopCalled {
		t.Fatal("expected Close to run lavish-axi stop")
	}
	if stopCtxErr != nil {
		t.Fatalf("lavish-axi stop received expired context: %v", stopCtxErr)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Close took too long (%v) with open SSE stream", elapsed)
	}
}
