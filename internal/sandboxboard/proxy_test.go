package sandboxboard

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
