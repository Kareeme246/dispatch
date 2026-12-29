package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/model"
)

type Client struct {
	runner execx.Runner
	binary string
}

func NewClient(runner execx.Runner) *Client {
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	return &Client{
		runner: runner,
		binary: "resource-monitor-axi",
	}
}

func (c *Client) Snapshot(ctx context.Context) (*model.ResourceSnapshot, error) {
	stdout, stderr, err := c.runner.Run(ctx, "", c.binary, "--json")
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg != "" {
			return nil, fmt.Errorf("%s --json failed: %w: %s", c.binary, err, msg)
		}
		return nil, fmt.Errorf("%s --json failed: %w", c.binary, err)
	}
	var snap model.ResourceSnapshot
	if err := json.Unmarshal(stdout, &snap); err != nil {
		return nil, fmt.Errorf("parse %s json: %w", c.binary, err)
	}
	if snap.Local != nil {
		snap.Local.IsLocal = true
		if snap.Local.Alias == "" {
			snap.Local.Alias = "local"
		}
	}
	for i := range snap.Hosts {
		if snap.Hosts[i].Alias == "" {
			snap.Hosts[i].Alias = snap.Hosts[i].Host
		}
	}
	return &snap, nil
}

func (c *Client) Available() bool {
	_, err := c.runner.LookPath(c.binary)
	return err == nil
}

func SelectHost(
	snapshot *model.ResourceSnapshot,
	requestedHost string,
	priority model.Priority,
	activeByHost map[string]int,
	cfg *config.Config,
	excluded map[string]string,
) (string, string, bool) {
	if snapshot == nil {
		return "", "no resource snapshot available", false
	}
	if cfg == nil {
		cfg = config.DefaultConfig("")
	}
	hosts := Hosts(snapshot, cfg)
	if len(hosts) == 0 {
		return "", "no hosts in resource snapshot", false
	}

	req := strings.TrimSpace(requestedHost)
	if req != "" && !strings.EqualFold(req, "auto") {
		for _, h := range hosts {
			if matchesHost(h, req) {
				active := hostActiveCount(h, activeByHost)
				ok, reason := evaluateEligibility(h, priority, active, cfg.Scheduler, excluded)
				if !ok {
					return "", reason, false
				}
				return h.Alias, fmt.Sprintf("selected requested host %s (verdict=%s cpu=%.0f%% mem=%.0f%% active=%d)", h.Alias, h.Verdict, h.CPUPct, h.MemPct, active), true
			}
		}
		return "", fmt.Sprintf("requested host %q not found in resource snapshot", req), false
	}

	type candidate struct {
		host    model.HostMetrics
		active  int
		tier    int
		score   float64
		origIdx int
	}

	var candidates []candidate
	var reasons []string

	for i, h := range hosts {
		active := hostActiveCount(h, activeByHost)
		ok, reason := evaluateEligibility(h, priority, active, cfg.Scheduler, excluded)
		if !ok {
			reasons = append(reasons, reason)
			continue
		}
		tier := verdictTier(h.Verdict)
		score := hostScore(h, active, cfg.Scheduler)
		candidates = append(candidates, candidate{
			host:    h,
			active:  active,
			tier:    tier,
			score:   score,
			origIdx: i,
		})
	}

	if len(candidates) == 0 {
		if len(reasons) == 0 {
			return "", "no eligible hosts available", false
		}
		return "", strings.Join(reasons, "; "), false
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].tier != candidates[j].tier {
			return candidates[i].tier < candidates[j].tier
		}
		if math.Abs(candidates[i].score-candidates[j].score) > 1e-9 {
			return candidates[i].score < candidates[j].score
		}
		return candidates[i].origIdx < candidates[j].origIdx
	})

	best := candidates[0]
	reason := fmt.Sprintf("auto-selected %s (verdict=%s cpu=%.0f%% mem=%.0f%% active=%d score=%.1f)", best.host.Alias, best.host.Verdict, best.host.CPUPct, best.host.MemPct, best.active, best.score)
	return best.host.Alias, reason, true
}

func Hosts(snapshot *model.ResourceSnapshot, cfg *config.Config) []model.HostMetrics {
	hosts := snapshot.AllHosts()
	for i := range hosts {
		hosts[i] = enrichHost(hosts[i], cfg)
	}
	return hosts
}

func Matches(h model.HostMetrics, name string) bool {
	return matchesHost(h, name)
}

func WithLimit(sched config.SchedulerConfig, h model.HostMetrics, limit int) config.SchedulerConfig {
	limits := make(map[string]int, len(sched.HostLimits)+1)
	for name, n := range sched.HostLimits {
		if !matchesHost(h, name) {
			limits[name] = n
		}
	}
	limits[h.Alias] = limit
	sched.HostLimits = limits
	return sched
}

func hostLimit(h model.HostMetrics, sched config.SchedulerConfig) (limit int, bounded bool) {
	for name, n := range sched.HostLimits {
		if matchesHost(h, name) {
			return n, true
		}
	}
	return sched.MaxConcurrentPerHost, sched.MaxConcurrentPerHost > 0
}

func hostScore(h model.HostMetrics, active int, sched config.SchedulerConfig) float64 {
	occupancy := float64(active) * 15
	if limit, bounded := hostLimit(h, sched); bounded && limit > 0 {
		occupancy = float64(active) / float64(limit) * 45
	}
	return h.CPUPct + h.MemPct*0.7 + occupancy
}

func verdictTier(verdict string) int {
	switch strings.ToLower(strings.TrimSpace(verdict)) {
	case "free":
		return 0
	case "busy":
		return 2
	default:
		return 1
	}
}

func evaluateEligibility(
	h model.HostMetrics,
	priority model.Priority,
	active int,
	sched config.SchedulerConfig,
	excluded map[string]string,
) (bool, string) {
	if reason, unfit := exclusionFor(h, excluded); unfit {
		return false, reason
	}
	if limit, bounded := hostLimit(h, sched); bounded && active >= limit {
		if limit == 0 {
			return false, fmt.Sprintf("host %s is set to take no runs", h.Alias)
		}
		return false, fmt.Sprintf("host %s at max concurrency (%d/%d)", h.Alias, active, limit)
	}

	verdict := strings.ToLower(strings.TrimSpace(h.Verdict))
	for _, disallowed := range sched.Thresholds.DisallowedVerdicts {
		if strings.EqualFold(strings.TrimSpace(disallowed), verdict) && verdict != "" {
			if h.Reason != "" {
				return false, fmt.Sprintf("host %s verdict is %s (%s)", h.Alias, h.Verdict, h.Reason)
			}
			return false, fmt.Sprintf("host %s verdict is %s", h.Alias, h.Verdict)
		}
	}

	if verdict == "busy" {
		if priority != model.PriorityCritical || !sched.AllowBusyForCritical {
			return false, fmt.Sprintf("host %s is busy", h.Alias)
		}
	}

	if sched.Thresholds.MaxCPUPct > 0 && h.CPUPct >= sched.Thresholds.MaxCPUPct {
		return false, fmt.Sprintf("host %s CPU %.0f%% >= %.0f%% threshold", h.Alias, h.CPUPct, sched.Thresholds.MaxCPUPct)
	}

	if sched.Thresholds.MaxMemPct > 0 && h.MemPct >= sched.Thresholds.MaxMemPct {
		return false, fmt.Sprintf("host %s memory %.0f%% >= %.0f%% threshold", h.Alias, h.MemPct, sched.Thresholds.MaxMemPct)
	}

	return true, ""
}

func enrichHost(h model.HostMetrics, cfg *config.Config) model.HostMetrics {
	if h.IsLocal && h.Alias == "" {
		h.Alias = "local"
	}
	if h.Alias == "" {
		h.Alias = h.Host
	}
	if cfg == nil {
		return h
	}
	for _, hc := range cfg.Hosts {
		if hostConfigMatches(hc, h) {
			if hc.Alias != "" && (!h.IsLocal || strings.EqualFold(hc.Alias, "local")) {
				h.Alias = hc.Alias
			}
			if h.RexHost == "" && hc.RexHost != "" {
				h.RexHost = hc.RexHost
			}
			break
		}
	}
	return h
}

func hostConfigMatches(hc config.HostConfig, h model.HostMetrics) bool {
	if hc.ResourceHost != "" && matchesHost(h, hc.ResourceHost) {
		return true
	}
	if hc.Alias != "" && matchesHost(h, hc.Alias) {
		return true
	}
	if hc.RexHost != "" && h.RexHost != "" && matchToken(h.RexHost, hc.RexHost) {
		return true
	}
	return false
}

func exclusionFor(h model.HostMetrics, excluded map[string]string) (string, bool) {
	for name, reason := range excluded {
		if matchesHost(h, name) {
			return reason, true
		}
	}
	return "", false
}

func hostActiveCount(h model.HostMetrics, activeByHost map[string]int) int {
	total := 0
	for name, count := range activeByHost {
		if matchesHost(h, name) {
			total += count
		}
	}
	return total
}

func matchesHost(h model.HostMetrics, requested string) bool {
	target := strings.TrimSpace(requested)
	if target == "" {
		return false
	}
	if strings.EqualFold(target, "local") && h.IsLocal {
		return true
	}
	candidates := []string{h.Alias, h.Host, h.RexHost}
	for _, c := range candidates {
		if matchToken(c, target) {
			return true
		}
	}
	return false
}

func matchToken(candidate, target string) bool {
	c := normalizeHostToken(candidate)
	t := normalizeHostToken(target)
	if c == "" || t == "" {
		return false
	}
	if c == t {
		return true
	}
	if shortHostName(c) == t || c == shortHostName(t) {
		return true
	}
	return false
}

func normalizeHostToken(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	if idx := strings.Index(s, "/"); idx >= 0 {
		s = s[:idx]
	}
	return s
}

func shortHostName(host string) string {
	host = normalizeHostToken(host)
	if idx := strings.Index(host, "."); idx > 0 {
		return host[:idx]
	}
	return host
}
