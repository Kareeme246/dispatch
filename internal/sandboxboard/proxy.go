package sandboxboard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	upstreamReadyLimit = 10 * time.Second
	shutdownLimit      = 5 * time.Second
	maxChromeHTMLBytes = 4 << 20
	maxCLIOutputBytes  = 2 << 20
)

var sessionURLPattern = regexp.MustCompile(`https?://[^\s"'<>]+/session/[A-Za-z0-9._-]+`)

type CLIResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	BoardURL string
}

type Runner interface {
	Run(ctx context.Context, env []string, stdin io.Reader, args ...string) (stdout, stderr string, exitCode int, err error)
	LookPath() (string, error)
}

type osLavishRunner struct{}

func (osLavishRunner) LookPath() (string, error) {
	return exec.LookPath("lavish-axi")
}

func (osLavishRunner) Run(ctx context.Context, env []string, stdin io.Reader, args ...string) (string, string, int, error) {
	bin, err := exec.LookPath("lavish-axi")
	if err != nil {
		return "", "", 1, fmt.Errorf("lavish-axi is not installed on the host; install it with 'npm install -g lavish-axi': %w", err)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = env
	cmd.Stdin = stdin
	var outBuf, errBuf cappedBuf
	outBuf.limit, errBuf.limit = maxCLIOutputBytes, maxCLIOutputBytes
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	runErr := cmd.Run()
	if runErr == nil || (errors.Is(runErr, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success()) {
		return outBuf.String(), errBuf.String(), 0, nil
	}
	if ctx.Err() != nil {
		return outBuf.String(), errBuf.String(), 130, ctx.Err()
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		return outBuf.String(), errBuf.String(), exitErr.ExitCode(), nil
	}
	return outBuf.String(), errBuf.String(), 1, runErr
}

type cappedBuf struct {
	bytes.Buffer
	limit int
}

func (b *cappedBuf) Write(p []byte) (int, error) {
	remain := b.limit - b.Len()
	if remain <= 0 {
		return len(p), nil
	}
	if len(p) > remain {
		_, _ = b.Buffer.Write(p[:remain])
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

type Options struct {
	StateDir        string
	Runner          Runner
	DetectTailscale func(context.Context) (TailscaleNet, bool)
	UpstreamURL     string
}

type Manager struct {
	mu              sync.Mutex
	stateDir        string
	runner          Runner
	detectTailscale func(context.Context) (TailscaleNet, bool)

	started      bool
	closed       bool
	upstreamURL  *url.URL
	upstreamPort int
	proxyPort    int
	publicOrigin string
	allowedHosts []string
	servers      []*http.Server
	ownUpstream  bool
}

func NewManager(opts Options) *Manager {
	runner := opts.Runner
	if runner == nil {
		runner = osLavishRunner{}
	}
	detect := opts.DetectTailscale
	if detect == nil {
		detect = DetectTailscale
	}
	m := &Manager{
		stateDir:        opts.StateDir,
		runner:          runner,
		detectTailscale: detect,
	}
	if opts.UpstreamURL != "" {
		if parsed, err := url.Parse(opts.UpstreamURL); err == nil {
			m.upstreamURL = parsed
			if p, err := strconv.Atoi(parsed.Port()); err == nil {
				m.upstreamPort = p
			}
		}
	}
	return m
}

func (m *Manager) StateDir() string { return m.stateDir }

func (m *Manager) PublicOrigin() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.publicOrigin
}

func (m *Manager) EnsureStarted(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("sandbox board manager is closed")
	}
	if m.started {
		return nil
	}
	if err := os.MkdirAll(m.stateDir, 0o700); err != nil {
		return fmt.Errorf("create sandbox lavish state dir: %w", err)
	}
	allocatedUpstream := false
	if m.upstreamURL == nil {
		if _, err := m.runner.LookPath(); err != nil {
			return errors.New("lavish-axi is not installed on the host; install it with 'npm install -g lavish-axi'")
		}
		stopCtx, cancel := context.WithTimeout(ctx, shutdownLimit)
		_, _, _, _ = m.runner.Run(stopCtx, isolatedEnvFor(0, m.stateDir), nil, "stop")
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		port, err := pickFreePort("127.0.0.1")
		if err != nil {
			return fmt.Errorf("allocate sandbox lavish port: %w", err)
		}
		parsed, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
		if err != nil {
			return err
		}
		m.upstreamPort = port
		m.upstreamURL = parsed
		m.ownUpstream = true
		allocatedUpstream = true
	}
	if err := m.startProxyListeners(ctx); err != nil {
		if allocatedUpstream {
			m.upstreamPort = 0
			m.upstreamURL = nil
			m.ownUpstream = false
		}
		return err
	}
	m.started = true
	return nil
}

func (m *Manager) startProxyListeners(ctx context.Context) error {
	loopLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen sandbox board proxy on loopback: %w", err)
	}
	tcpAddr, ok := loopLn.Addr().(*net.TCPAddr)
	if !ok {
		_ = loopLn.Close()
		return errors.New("unexpected listener address for sandbox board proxy")
	}
	m.proxyPort = tcpAddr.Port
	m.publicOrigin = fmt.Sprintf("http://127.0.0.1:%d", m.proxyPort)
	listeners := []net.Listener{loopLn}
	extraHosts := []string{}

	if ts, ok := m.detectTailscale(ctx); ok && ts.IPv4 != "" {
		if tsLn, err := net.Listen("tcp", net.JoinHostPort(ts.IPv4, strconv.Itoa(m.proxyPort))); err == nil {
			listeners = append(listeners, tsLn)
			extraHosts = append(extraHosts, ts.IPv4)
			if ts.DNSName != "" {
				extraHosts = append(extraHosts, ts.DNSName)
				m.publicOrigin = fmt.Sprintf("http://%s:%d", ts.DNSName, m.proxyPort)
			} else {
				m.publicOrigin = fmt.Sprintf("http://%s:%d", ts.IPv4, m.proxyPort)
			}
		}
	}
	m.allowedHosts = extraHosts
	handler := m.newProxyHandler()
	for _, ln := range listeners {
		srv := &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
		}
		m.servers = append(m.servers, srv)
		go func(l net.Listener, s *http.Server) {
			_ = s.Serve(l)
		}(ln, srv)
	}
	return nil
}

func (m *Manager) newProxyHandler() http.Handler {
	upstream := m.upstreamURL
	allowed := append([]string(nil), m.allowedHosts...)

	rp := &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(upstream)
			pr.Out.Host = pr.In.Host
			pr.Out.Header.Set("X-Forwarded-Host", pr.In.Host)
			pr.Out.Header.Set("X-Forwarded-Proto", "http")
			if sessionPathPattern.MatchString(pr.In.URL.Path) {
				pr.Out.Header.Set("Accept-Encoding", "identity")
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			reqPath := resp.Request.URL.Path
			reqHost := strings.TrimSpace(resp.Request.Host)
			origin := "http://" + reqHost

			if match := artifactPathPattern.FindStringSubmatch(reqPath); len(match) == 2 {
				resp.Header.Set("Content-Security-Policy", ArtifactCSP(origin, match[1]))
				resp.Header.Set("X-Content-Type-Options", "nosniff")
				resp.Header.Set("Referrer-Policy", "no-referrer")
				return nil
			}
			if exportPathPattern.MatchString(reqPath) {
				resp.Header.Set("Content-Security-Policy", ExportCSP())
				resp.Header.Set("X-Content-Type-Options", "nosniff")
				resp.Header.Set("Referrer-Policy", "no-referrer")
				return nil
			}
			if sessionPathPattern.MatchString(reqPath) && resp.StatusCode == http.StatusOK && strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
				raw, err := io.ReadAll(io.LimitReader(resp.Body, maxChromeHTMLBytes+1))
				_ = resp.Body.Close()
				if err != nil {
					return err
				}
				if len(raw) > maxChromeHTMLBytes {
					return errors.New("lavish chrome page exceeded maximum size")
				}
				rewritten := TightenChromeHTML(raw)
				resp.Body = io.NopCloser(bytes.NewReader(rewritten))
				resp.ContentLength = int64(len(rewritten))
				resp.Header.Set("Content-Length", strconv.Itoa(len(rewritten)))
				resp.Header.Del("Content-Encoding")
			}
			return nil
		},
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !AllowedHost(r.Host, allowed) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if !OriginAllowed(r, allowed) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		if !RouteAllowed(r.Method, r.URL.Path) {
			http.Error(w, "forbidden route", http.StatusForbidden)
			return
		}
		rp.ServeHTTP(w, r)
	})
}

func (m *Manager) isolatedEnv() []string {
	m.mu.Lock()
	port := m.upstreamPort
	stateDir := m.stateDir
	m.mu.Unlock()
	return isolatedEnvFor(port, stateDir)
}

func isolatedEnvFor(port int, stateDir string) []string {
	env := make([]string, 0, len(os.Environ())+8)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "LAVISH_AXI_") || strings.HasPrefix(kv, "SSH_AUTH_SOCK=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"LAVISH_AXI_STATE_DIR="+stateDir,
		"LAVISH_AXI_HOST=127.0.0.1",
		"LAVISH_AXI_NO_OPEN=1",
		"LAVISH_AXI_IDLE_TIMEOUT_MS=0",
		"LAVISH_AXI_DISCONNECT_GRACE_MS=off",
		"LAVISH_AXI_ALLOWED_HOSTS=*",
	)
	if port > 0 {
		env = append(env, "LAVISH_AXI_PORT="+strconv.Itoa(port))
	}
	return env
}

func (m *Manager) RewriteURL(text string) (rewritten, boardURL string) {
	m.mu.Lock()
	upstream := ""
	if m.upstreamURL != nil {
		upstream = strings.TrimRight(m.upstreamURL.String(), "/")
	}
	public := strings.TrimRight(m.publicOrigin, "/")
	m.mu.Unlock()

	if upstream == "" || public == "" {
		return text, ""
	}
	rewritten = strings.ReplaceAll(text, upstream, public)
	for _, candidate := range sessionURLPattern.FindAllString(rewritten, -1) {
		if strings.HasPrefix(candidate, public+"/session/") {
			boardURL = candidate
		}
	}
	return rewritten, boardURL
}

func (m *Manager) RunCLI(ctx context.Context, stdin io.Reader, args ...string) (CLIResult, error) {
	if err := m.EnsureStarted(ctx); err != nil {
		return CLIResult{Stderr: err.Error() + "\n", ExitCode: 1}, err
	}
	stdout, stderr, code, err := m.runner.Run(ctx, m.isolatedEnv(), stdin, args...)
	if err != nil {
		return CLIResult{Stdout: stdout, Stderr: stderr, ExitCode: code}, err
	}
	outRewritten, boardURL := m.RewriteURL(stdout)
	errRewritten, _ := m.RewriteURL(stderr)
	return CLIResult{
		Stdout:   outRewritten,
		Stderr:   errRewritten,
		ExitCode: code,
		BoardURL: boardURL,
	}, nil
}

func (m *Manager) OpenBoard(ctx context.Context, hostHTMLPath string) (string, error) {
	res, err := m.RunCLI(ctx, nil, hostHTMLPath, "--no-open")
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		if msg == "" {
			msg = fmt.Sprintf("lavish-axi exited with status %d", res.ExitCode)
		}
		return "", errors.New(msg)
	}
	if res.BoardURL == "" {
		return "", errors.New("lavish-axi did not return a session URL")
	}
	return res.BoardURL, nil
}

func (m *Manager) IsManagedURL(raw string) bool {
	m.mu.Lock()
	public := strings.TrimRight(m.publicOrigin, "/")
	m.mu.Unlock()
	if public == "" {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(raw), public+"/session/")
}

func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	servers := m.servers
	m.servers = nil
	ownUpstream := m.ownUpstream
	started := m.started
	m.mu.Unlock()

	if started && ownUpstream {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), shutdownLimit)
		_, _, _, _ = m.runner.Run(stopCtx, m.isolatedEnv(), nil, "stop")
		stopCancel()
	}

	srvCtx, srvCancel := context.WithTimeout(context.Background(), shutdownLimit)
	defer srvCancel()

	var errs []error
	for _, srv := range servers {
		if err := srv.Shutdown(srvCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			if closeErr := srv.Close(); closeErr != nil && !errors.Is(closeErr, http.ErrServerClosed) {
				errs = append(errs, closeErr)
			}
		}
	}
	return errors.Join(errs...)
}

func pickFreePort(host string) (int, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return 0, err
	}
	defer func() { _ = ln.Close() }()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("unexpected listener address")
	}
	return addr.Port, nil
}

type pathRewrite struct {
	from string
	to   string
}

func replaceLongestFirst(text string, rewrites []pathRewrite) string {
	if len(rewrites) == 0 {
		return text
	}
	ordered := slices.Clone(rewrites)
	slices.SortFunc(ordered, func(a, b pathRewrite) int {
		if len(a.from) != len(b.from) {
			return len(b.from) - len(a.from)
		}
		return strings.Compare(a.from, b.from)
	})
	out := text
	for _, rw := range ordered {
		if rw.from != "" {
			out = strings.ReplaceAll(out, rw.from, rw.to)
		}
	}
	return out
}

func redactHostPaths(text, hostArtifactDir, sandboxArtifactDir, hostStateDir, sandboxInboxDir string) string {
	var rewrites []pathRewrite
	if hostArtifactDir != "" && sandboxArtifactDir != "" {
		cleanHost := filepath.Clean(hostArtifactDir)
		rewrites = append(rewrites, pathRewrite{from: cleanHost, to: sandboxArtifactDir})
		if resolved, err := filepath.EvalSymlinks(cleanHost); err == nil && resolved != cleanHost {
			rewrites = append(rewrites, pathRewrite{from: resolved, to: sandboxArtifactDir})
		}
	}
	if hostStateDir != "" && sandboxInboxDir != "" {
		cleanState := filepath.Clean(hostStateDir)
		rewrites = append(rewrites, pathRewrite{from: cleanState, to: sandboxInboxDir})
		if resolved, err := filepath.EvalSymlinks(cleanState); err == nil && resolved != cleanState {
			rewrites = append(rewrites, pathRewrite{from: resolved, to: sandboxInboxDir})
		}
	}
	return replaceLongestFirst(text, rewrites)
}
