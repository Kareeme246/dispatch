package hosts

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/resources"
	"github.com/Kareeme246/dispatch/internal/rex"
)

type RegisterRequest struct {
	Alias        string `json:"alias"`
	Transport    string `json:"transport,omitempty"`
	Address      string `json:"address,omitempty"`
	User         string `json:"user,omitempty"`
	Port         int    `json:"port,omitempty"`
	RexEndpoint  string `json:"rex_endpoint,omitempty"`
	ProjectsRoot string `json:"projects_root,omitempty"`
	SetupRex     bool   `json:"setup_rex,omitempty"`
	AddMonitor   bool   `json:"add_monitor,omitempty"`
	SkipProbe    bool   `json:"skip_probe,omitempty"`
}

type RegisterResult struct {
	Host                config.HostConfig `json:"host"`
	Reachable           bool              `json:"reachable"`
	RexRegistered       bool              `json:"rex_registered"`
	RexInstalled        bool              `json:"rex_installed"`
	MonitorAdded        bool              `json:"monitor_added"`
	TreehouseInstalled  bool              `json:"treehouse_installed"`
	GHAxiInstalled      bool              `json:"gh_axi_installed"`
	LavishInstalled     bool              `json:"lavish_installed"`
	NoMistakesInstalled bool              `json:"no_mistakes_installed"`
	Harnesses           []string          `json:"harnesses,omitempty"`
	Warnings            []string          `json:"warnings,omitempty"`
}

type Manager struct {
	cfg       *config.Config
	runner    execx.Runner
	rexClient *rex.Client
	resClient *resources.Client
	harnesses *harness.Registry

	mu    sync.RWMutex
	fresh []config.HostConfig
}

func (m *Manager) SetHosts(hosts []config.HostConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fresh = append([]config.HostConfig{}, hosts...)
}

func (m *Manager) configured() []config.HostConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.fresh != nil {
		return m.fresh
	}
	return m.cfg.Hosts
}

func (m *Manager) Find(name string) (config.HostConfig, bool) {
	if hc := m.findHostConfig(name); hc != nil {
		return *hc, true
	}
	return config.HostConfig{}, false
}

func NewManager(cfg *config.Config, runner execx.Runner, rexClient *rex.Client, resClient *resources.Client, harnesses *harness.Registry) *Manager {
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	if rexClient == nil {
		rexClient = rex.NewClient(runner)
	}
	if resClient == nil {
		resClient = resources.NewClient(runner)
	}
	if harnesses == nil {
		harnesses = harness.NewRegistry(cfg, runner)
	}
	return &Manager{
		cfg:       cfg,
		runner:    runner,
		rexClient: rexClient,
		resClient: resClient,
		harnesses: harnesses,
	}
}

func (m *Manager) Register(ctx context.Context, req RegisterRequest) (RegisterResult, error) {
	alias := strings.TrimSpace(req.Alias)
	if alias == "" {
		return RegisterResult{}, fmt.Errorf("host alias is required")
	}
	if strings.EqualFold(alias, "local") || strings.EqualFold(alias, "auto") {
		return RegisterResult{}, fmt.Errorf("host alias %q is reserved", alias)
	}

	transport := strings.ToLower(strings.TrimSpace(req.Transport))
	if transport == "" {
		transport = "rex"
	}
	if transport != "rex" {
		return RegisterResult{}, fmt.Errorf("unsupported transport %q (only \"rex\" is supported)", transport)
	}

	rexEndpoint, sshTarget, resourceHost, sshPort := resolveRexEndpoints(alias, req)

	hc := config.HostConfig{
		Alias:        alias,
		Transport:    "rex",
		SSH:          sshTarget,
		RexHost:      alias,
		ResourceHost: firstNonEmpty(resourceHost, alias),
		ProjectsRoot: strings.TrimSpace(req.ProjectsRoot),
	}

	res := RegisterResult{Host: hc}

	setupSucceeded := false
	var setupErr error
	if req.SetupRex {
		_, stderr, err := m.runner.Run(ctx, "", "rex", "server", "install", rexEndpoint)
		if err != nil {
			setupErr = fmt.Errorf("rex server install failed: %s", firstLine(string(stderr), err.Error()))
			res.Warnings = append(res.Warnings, setupErr.Error())
		} else {
			setupSucceeded = true
			res.RexInstalled = true
		}
	}

	stdout, stderr, err := m.runner.Run(ctx, "", "rex", "hosts", "add", alias, rexEndpoint)
	if err != nil {
		addErrMsg := firstLine(string(stderr), err.Error())
		if isHostAlreadyExistsErr(stdout, stderr, err) {
			res.RexRegistered = true
			res.RexInstalled = true
		} else {
			if !setupSucceeded {
				if setupErr != nil {
					return res, fmt.Errorf("failed to register rex host %q (%s): %w; rex hosts add failed: %s", alias, rexEndpoint, setupErr, addErrMsg)
				}
				return res, fmt.Errorf("failed to register rex host %q (%s): rex hosts add failed: %s", alias, rexEndpoint, addErrMsg)
			}
			res.Warnings = append(res.Warnings, fmt.Sprintf("rex hosts add warning after server install: %s", addErrMsg))
		}
	} else {
		res.RexRegistered = true
		res.RexInstalled = true
	}

	if !req.SkipProbe && sshTarget != "" {
		probeArgs := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=5"}
		if sshPort > 0 {
			probeArgs = append(probeArgs, "-p", strconv.Itoa(sshPort))
		}
		probeScript := strings.Join([]string{
			"printf 'ok\\n'",
			"command -v treehouse >/dev/null 2>&1 && echo treehouse=1 || echo treehouse=0",
			"command -v rex >/dev/null 2>&1 && echo rex=1 || echo rex=0",
			"command -v gh-axi >/dev/null 2>&1 && echo gh-axi=1 || echo gh-axi=0",
			"command -v lavish-axi >/dev/null 2>&1 && echo lavish-axi=1 || echo lavish-axi=0",
			"command -v no-mistakes >/dev/null 2>&1 && echo no-mistakes=1 || echo no-mistakes=0",
		}, "; ")
		probeArgs = append(probeArgs, sshTarget, "sh", "-lc", probeScript)
		out, pstderr, perr := m.runner.Run(ctx, "", "ssh", probeArgs...)
		if perr != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("worker readiness probe failed (%s): %s", sshTarget, firstLine(string(pstderr), perr.Error())))
		} else {
			res.Reachable = true
			for _, line := range strings.Split(string(out), "\n") {
				switch strings.TrimSpace(line) {
				case "treehouse=1":
					res.TreehouseInstalled = true
				case "rex=1":
					res.RexInstalled = true
				case "gh-axi=1":
					res.GHAxiInstalled = true
				case "lavish-axi=1":
					res.LavishInstalled = true
				case "no-mistakes=1":
					res.NoMistakesInstalled = true
				}
			}
			if detected, derr := m.harnesses.DetectRemote(ctx, sshTarget); derr == nil {
				for _, h := range detected {
					if h.Installed {
						res.Harnesses = append(res.Harnesses, h.Name)
					}
				}
			}
		}
	}

	if req.AddMonitor {
		monTarget := firstNonEmpty(resourceHost, alias)
		_, mstderr, merr := m.runner.Run(ctx, "", "resource-monitor-axi", "add", monTarget)
		if merr != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("resource-monitor-axi add warning: %s", firstLine(string(mstderr), merr.Error())))
		} else {
			res.MonitorAdded = true
		}
	}

	if err := m.cfg.Update(func(c *config.Config) { upsertHostConfig(c, hc) }); err != nil {
		return res, fmt.Errorf("save config: %w", err)
	}
	return res, nil
}

func resolveRexEndpoints(alias string, req RegisterRequest) (rexEndpoint, sshTarget, resourceHost string, sshPort int) {
	sshPort = req.Port
	raw := firstNonEmpty(req.RexEndpoint, req.Address, alias)

	if strings.Contains(raw, "://") {
		rexEndpoint = raw
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			host := u.Hostname()
			resourceHost = host
			if p := u.Port(); p != "" && sshPort == 0 {
				if parsedPort, perr := strconv.Atoi(p); perr == nil {
					sshPort = parsedPort
				}
			}
			user := ""
			if u.User != nil {
				user = u.User.Username()
			}
			if user == "" {
				user = strings.TrimSpace(req.User)
			}
			addr := strings.TrimSpace(req.Address)
			if addr != "" && !strings.Contains(addr, "://") {
				sshTarget = addr
				if user != "" && !strings.Contains(sshTarget, "@") {
					sshTarget = user + "@" + sshTarget
				}
			} else if host != "" {
				if user != "" {
					sshTarget = user + "@" + host
				} else {
					sshTarget = host
				}
			}
		}
		if resourceHost == "" {
			resourceHost = alias
		}
		return rexEndpoint, sshTarget, resourceHost, sshPort
	}

	target := raw
	if strings.TrimSpace(req.User) != "" && !strings.Contains(target, "@") {
		target = strings.TrimSpace(req.User) + "@" + target
	}
	sshTarget = target
	if idx := strings.Index(target, "@"); idx >= 0 {
		resourceHost = target[idx+1:]
	} else {
		resourceHost = target
	}
	if sshPort > 0 {
		rexEndpoint = fmt.Sprintf("ssh://%s:%d", target, sshPort)
	} else {
		rexEndpoint = "ssh://" + target
	}
	return rexEndpoint, sshTarget, resourceHost, sshPort
}

func (m *Manager) Remove(alias string) error {
	alias = strings.TrimSpace(alias)
	idx := -1
	for i, h := range m.cfg.Hosts {
		if strings.EqualFold(h.Alias, alias) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("host %q not found in config", alias)
	}
	removed := m.cfg.Hosts[idx].Alias
	return m.cfg.Update(func(c *config.Config) {
		c.Hosts = slices.DeleteFunc(c.Hosts, func(h config.HostConfig) bool { return h.Alias == removed })
	})
}

func (m *Manager) Sync(ctx context.Context) ([]config.HostConfig, error) {
	added := make([]config.HostConfig, 0)
	if rexHosts, err := m.rexClient.Hosts(ctx); err == nil {
		for _, rh := range rexHosts {
			label := strings.TrimSpace(rh.Label)
			if label == "" {
				continue
			}
			if m.findHostConfig(label) != nil {
				continue
			}
			hc := config.HostConfig{
				Alias:        label,
				Transport:    "rex",
				SSH:          label,
				RexHost:      label,
				ResourceHost: label,
			}
			upsertHostConfig(m.cfg, hc)
			added = append(added, hc)
		}
	}
	if snap, err := m.resClient.Snapshot(ctx); err == nil && snap != nil {
		for _, rm := range snap.Hosts {
			alias := shortAlias(rm.Host)
			if alias == "" || m.findHostConfig(alias) != nil {
				continue
			}
			hc := config.HostConfig{
				Alias:        alias,
				Transport:    "rex",
				SSH:          rm.Host,
				RexHost:      alias,
				ResourceHost: rm.Host,
			}
			upsertHostConfig(m.cfg, hc)
			added = append(added, hc)
		}
	}
	if len(added) > 0 {
		if err := m.cfg.Update(func(c *config.Config) {
			for _, hc := range added {
				upsertHostConfig(c, hc)
			}
		}); err != nil {
			return added, err
		}
	}
	return added, nil
}

func (m *Manager) ListAll(ctx context.Context, snap *model.ResourceSnapshot, activeByHost map[string]int) []model.HostMetrics {
	byAlias := make(map[string]model.HostMetrics)
	order := make([]string, 0)
	activeByShort := make(map[string]int, len(activeByHost))
	for host, n := range activeByHost {
		activeByShort[strings.ToLower(shortAlias(host))] += n
	}
	activeFor := func(hm model.HostMetrics) int {
		return activeByShort[strings.ToLower(shortAlias(firstNonEmpty(hm.Alias, hm.Host)))]
	}

	addOrUpdate := func(hm model.HostMetrics) {
		key := strings.ToLower(hm.Alias)
		if key == "" {
			key = strings.ToLower(shortAlias(hm.Host))
		}
		if key == "" {
			return
		}
		hm.ActiveRuns = activeFor(hm)
		if existing, ok := byAlias[key]; ok {
			if hm.Verdict != "" && hm.Verdict != "unknown" {
				existing.Verdict = hm.Verdict
				existing.CPUPct = hm.CPUPct
				existing.MemPct = hm.MemPct
				existing.MemPressure = hm.MemPressure
				existing.GPUPct = hm.GPUPct
				existing.Load1 = hm.Load1
				existing.Load5 = hm.Load5
				existing.Cores = hm.Cores
				existing.DiskFreeGB = hm.DiskFreeGB
				existing.SimsFree = hm.SimsFree
				existing.Reason = hm.Reason
			}
			if hm.RexHost != "" {
				existing.RexHost = hm.RexHost
			}
			if hm.Host != "" {
				existing.Host = hm.Host
			}
			existing.ActiveRuns = activeFor(existing)
			byAlias[key] = existing
			return
		}
		byAlias[key] = hm
		order = append(order, key)
	}

	if snap != nil {
		for _, h := range snap.AllHosts() {
			alias := h.Alias
			if !h.IsLocal {
				alias = shortAlias(h.Host)
				if hc := m.matchResourceHost(h.Host); hc != nil {
					alias = hc.Alias
					h.RexHost = hc.RexHost
				}
			}
			h.Alias = alias
			addOrUpdate(h)
		}
	}

	if _, ok := byAlias["local"]; !ok {
		addOrUpdate(model.HostMetrics{
			Host:    "local",
			Alias:   "local",
			IsLocal: true,
			Verdict: "free",
			Reason:  "local host",
		})
	}

	for _, hc := range m.configured() {
		addOrUpdate(model.HostMetrics{
			Host:    firstNonEmpty(hc.ResourceHost, hc.SSH, hc.Alias),
			Alias:   hc.Alias,
			Verdict: "unknown",
			RexHost: firstNonEmpty(hc.RexHost, hc.Alias),
			Reason:  "configured (" + firstNonEmpty(hc.Transport, "rex") + ")",
		})
	}

	if rexHosts, err := m.rexClient.Hosts(ctx); err == nil {
		for _, rh := range rexHosts {
			label := strings.TrimSpace(rh.Label)
			if label == "" {
				continue
			}
			addOrUpdate(model.HostMetrics{
				Host:    label,
				Alias:   label,
				Verdict: "unknown",
				RexHost: label,
				Reason:  "rex host",
			})
		}
	}

	out := make([]model.HostMetrics, 0, len(order))
	for _, k := range order {
		h := byAlias[k]
		if hc := m.findHostConfig(h.Alias); !h.IsLocal && (hc == nil || !hc.Server) {
			h.Link = model.LinkNotSetUp
		}
		out = append(out, h)
	}
	return out
}

func (m *Manager) ResolveTarget(alias string) (sshTarget string, rexHost string) {
	if alias == "" || strings.EqualFold(alias, "local") {
		return "", ""
	}
	if hc := m.findHostConfig(alias); hc != nil {
		return firstNonEmpty(hc.SSH, hc.ResourceHost, hc.Alias), firstNonEmpty(hc.RexHost, hc.Alias)
	}
	return alias, shortAlias(alias)
}

func (m *Manager) ResolveSSHTarget(ctx context.Context, alias string) (sshTarget string, rexHost string) {
	if m.findHostConfig(alias) == nil && m.resClient != nil {
		if snap, err := m.resClient.Snapshot(ctx); err == nil && snap != nil {
			needle := strings.ToLower(strings.TrimSpace(alias))
			for _, h := range snap.Hosts {
				host := strings.TrimSpace(h.Host)
				if host == "" {
					continue
				}
				if strings.ToLower(host) == needle || strings.ToLower(shortAlias(host)) == needle || strings.ToLower(strings.TrimSpace(h.Alias)) == needle {
					return host, shortAlias(host)
				}
			}
		}
	}
	return m.ResolveTarget(alias)
}

func (m *Manager) findHostConfig(alias string) *config.HostConfig {
	needle := strings.ToLower(strings.TrimSpace(alias))
	hosts := m.configured()
	for i := range hosts {
		h := &hosts[i]
		if strings.ToLower(h.Alias) == needle || strings.ToLower(h.RexHost) == needle || strings.ToLower(h.ResourceHost) == needle || strings.ToLower(shortAlias(h.ResourceHost)) == needle {
			return h
		}
	}
	return nil
}

func Names(hc config.HostConfig, name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || name == "local" {
		return false
	}
	for _, known := range []string{hc.Alias, hc.RexHost, hc.ResourceHost, hc.SSH} {
		known = strings.ToLower(strings.TrimSpace(known))
		if known == "" {
			continue
		}
		if known == name || shortName(known) == shortName(name) {
			return true
		}
	}
	return false
}

func shortName(host string) string {
	if net.ParseIP(host) != nil {
		return host
	}
	return shortAlias(host)
}

func (m *Manager) matchResourceHost(host string) *config.HostConfig {
	needle := strings.ToLower(strings.TrimSpace(host))
	short := strings.ToLower(shortAlias(host))
	hosts := m.configured()
	for i := range hosts {
		h := &hosts[i]
		if strings.ToLower(h.ResourceHost) == needle || strings.ToLower(h.Alias) == short || strings.ToLower(h.SSH) == needle {
			return h
		}
	}
	return nil
}

func upsertHostConfig(cfg *config.Config, hc config.HostConfig) {
	for i := range cfg.Hosts {
		if strings.EqualFold(cfg.Hosts[i].Alias, hc.Alias) {
			hc.Server, hc.Socket = cfg.Hosts[i].Server, cfg.Hosts[i].Socket
			cfg.Hosts[i] = hc
			return
		}
	}
	cfg.Hosts = append(cfg.Hosts, hc)
}

func shortAlias(host string) string {
	host = strings.TrimSpace(host)
	if idx := strings.Index(host, "@"); idx >= 0 {
		host = host[idx+1:]
	}
	if idx := strings.Index(host, "."); idx > 0 {
		return host[:idx]
	}
	return host
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isHostAlreadyExistsErr(stdout, stderr []byte, err error) bool {
	combined := strings.ToLower(string(stdout) + " " + string(stderr))
	if err != nil {
		combined += " " + strings.ToLower(err.Error())
	}
	for _, marker := range []string{
		"already exists",
		"duplicate",
		"already registered",
	} {
		if strings.Contains(combined, marker) {
			return true
		}
	}
	return false
}

func firstLine(s string, fallback string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return fallback
	}
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return s
}
