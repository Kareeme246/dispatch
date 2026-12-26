package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

const (
	agyLogFileName            = "agy.log"
	sessionDiscoverCooldown   = 10 * time.Second
	sessionDiscoverTimeout    = 5 * time.Second
	sessionStartSkewAllowance = 2 * time.Minute
	sessionRecheckSettle      = time.Minute
	agySummarySQL             = "SELECT conversation_id, workspace_uris, last_modified_time FROM conversation_summaries ORDER BY last_modified_time DESC LIMIT 50;"
)

var agyLogSessionPattern = regexp.MustCompile(`(?:Created|Streaming) conversation ([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})`)

func (d *Daemon) agyLogPathForRun(run model.Run, rexHost string) string {
	if d.harnesses == nil || d.harnesses.AdapterFor(run.Harness) != "agy" {
		return ""
	}
	if isRemoteRexHost(rexHost) {
		return "~/.dispatch/runs/" + sanitizeSlug(run.Project) + "/" + run.ID + "/" + agyLogFileName
	}
	if strings.TrimSpace(run.RunDir) == "" {
		return ""
	}
	return filepath.Join(run.RunDir, agyLogFileName)
}

func (d *Daemon) buildRunInteractiveCommand(ctx context.Context, run *model.Run, project model.Project, envArtifactDir, runBranch, finishScript, sysPromptPath, taskPromptPath, rexHost string) ([]string, error) {
	if strings.TrimSpace(run.HarnessSessionID) == "" && d.harnesses != nil {
		if sid := d.harnesses.NewSessionID(run.Harness); sid != "" {
			run.HarnessSessionID = sid
			_ = d.saveProvisioning(run)
		}
	}
	dispatchEnv := d.buildRunDispatchEnv(*run, project, envArtifactDir, runBranch, finishScript)
	return d.trustedHarnesses(ctx, *run, run.WorktreePath).BuildInteractiveCommandWithOptions(run.Harness, run.Model, run.Effort, harness.InteractiveOptions{
		SystemPromptFile: sysPromptPath,
		TaskPromptFile:   taskPromptPath,
		Env:              dispatchEnv,
		SessionID:        run.HarnessSessionID,
		LogFile:          d.agyLogPathForRun(*run, rexHost),
	})
}

func (d *Daemon) shouldProbeSessionID(runID string, now time.Time, force bool) bool {
	if force || d.recovery == nil {
		return true
	}
	d.recovery.mu.Lock()
	defer d.recovery.mu.Unlock()
	if last, ok := d.recovery.sessionProbeAt[runID]; ok && now.Sub(last) < sessionDiscoverCooldown {
		return false
	}
	d.recovery.sessionProbeAt[runID] = now
	return true
}

func (d *Daemon) clearSessionProbe(runID string) {
	if d.recovery == nil {
		return
	}
	d.recovery.mu.Lock()
	delete(d.recovery.sessionProbeAt, runID)
	d.recovery.mu.Unlock()
}

func (d *Daemon) collectAssignedSessionIDs(excludeRunID string) map[string]bool {
	out := make(map[string]bool)
	if d.store == nil {
		return out
	}
	runs, err := d.store.ListRuns(store.RunFilter{})
	if err != nil {
		return out
	}
	for _, r := range runs {
		if r.ID == excludeRunID {
			continue
		}
		if sid := strings.TrimSpace(r.HarnessSessionID); sid != "" {
			out[sid] = true
		}
	}
	return out
}

type sessionProbe struct {
	ran bool
	id  string
}

func (d *Daemon) probeSessionID(ctx context.Context, run model.Run, rexHost string, now time.Time, force bool) sessionProbe {
	if d.harnesses == nil || !d.harnesses.NeedsSessionDiscovery(run.Harness) {
		return sessionProbe{}
	}
	if strings.TrimSpace(run.HarnessSessionID) != "" && run.SessionRecheckFrom == nil {
		return sessionProbe{}
	}
	if !d.shouldProbeSessionID(run.ID, now, force) {
		return sessionProbe{}
	}
	exclude := d.collectAssignedSessionIDs(run.ID)
	discovered := d.discoverHarnessSessionID(ctx, run, rexHost, exclude)
	if discovered != "" {
		d.clearSessionProbe(run.ID)
	}
	return sessionProbe{ran: true, id: discovered}
}

func (d *Daemon) bindSessionProbe(run *model.Run, probe sessionProbe, now time.Time) bool {
	if !probe.ran {
		return false
	}
	if probe.id != "" && probe.id != run.HarnessSessionID {
		run.HarnessSessionID = probe.id
		run.SessionRecheckFrom = nil
		d.logDiscoveredSessionID(*run, now)
		return true
	}
	if run.SessionRecheckFrom != nil && !now.Before(run.SessionRecheckFrom.Add(sessionRecheckSettle)) {
		run.SessionRecheckFrom = nil
		return true
	}
	return false
}

func (d *Daemon) captureSessionID(ctx context.Context, run *model.Run) {
	probe := d.probeSessionID(ctx, *run, d.resolveRunRexHost(*run), d.now(), true)
	d.pollMu.Lock()
	defer d.pollMu.Unlock()
	if !d.bindSessionProbe(run, probe, d.now()) {
		return
	}
	if updated, err := d.store.UpdateRun(*run); err == nil {
		*run = updated
	}
}

func (d *Daemon) logDiscoveredSessionID(run model.Run, now time.Time) {
	if strings.TrimSpace(run.HarnessSessionID) == "" {
		return
	}
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "session_bound",
		Status:    run.Status,
		Message:   "captured harness session " + run.HarnessSessionID,
		Source:    "daemon",
	})
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "harness",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "harness.session_discovered",
		Details: map[string]any{
			"harness":            run.Harness,
			"harness_session_id": run.HarnessSessionID,
		},
	})
}

func (d *Daemon) discoverHarnessSessionID(ctx context.Context, run model.Run, rexHost string, exclude map[string]bool) string {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, sessionDiscoverTimeout)
	defer cancel()

	startedAt := run.CreatedAt
	if run.StartedAt != nil && !run.StartedAt.IsZero() {
		startedAt = *run.StartedAt
	}
	if run.SessionRecheckFrom != nil {
		startedAt = *run.SessionRecheckFrom
	}

	adapter := d.harnesses.AdapterFor(run.Harness)
	if isRemoteRexHost(rexHost) {
		return d.discoverRemoteSessionID(probeCtx, adapter, run, startedAt, exclude)
	}

	switch adapter {
	case "agy":
		return d.discoverLocalAgySessionID(probeCtx, run, startedAt, exclude)
	case "codex":
		return d.discoverLocalCodexSessionID(run, startedAt, exclude)
	default:
		return ""
	}
}

func (d *Daemon) discoverLocalAgySessionID(ctx context.Context, run model.Run, startedAt time.Time, exclude map[string]bool) string {
	if strings.TrimSpace(run.RunDir) != "" {
		if data, err := os.ReadFile(filepath.Join(run.RunDir, agyLogFileName)); err == nil {
			if sid := parseAgyLogSessionID(string(data)); sid != "" && !exclude[sid] {
				return sid
			}
		}
	}
	if strings.TrimSpace(run.WorktreePath) == "" || d.runner == nil {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	dbPath := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
	if _, err := os.Stat(dbPath); err != nil {
		return ""
	}
	out, _, err := d.runner.Run(ctx, "", "sqlite3", "-readonly", "-separator", "\t", dbPath, agySummarySQL)
	if err != nil || len(out) == 0 {
		return ""
	}
	return matchAgySummaryRows(string(out), localWorktreeCandidates(run.WorktreePath), startedAt, exclude)
}

func (d *Daemon) discoverLocalCodexSessionID(run model.Run, startedAt time.Time, exclude map[string]bool) string {
	if strings.TrimSpace(run.WorktreePath) == "" {
		return ""
	}
	codexHome := d.harnesses.CodexHomeLocal(run.Harness)
	if strings.TrimSpace(codexHome) == "" {
		return ""
	}
	sessionsDir := filepath.Join(codexHome, "sessions")
	headers := readLocalCodexRolloutHeaders(sessionsDir, startedAt)
	if len(headers) == 0 {
		return ""
	}
	return matchCodexRolloutHeaders(headers, localWorktreeCandidates(run.WorktreePath), startedAt, exclude)
}

func (d *Daemon) discoverRemoteSessionID(ctx context.Context, adapter string, run model.Run, startedAt time.Time, exclude map[string]bool) string {
	if d.runner == nil || d.hosts == nil {
		return ""
	}
	sshTarget, _ := d.hosts.ResolveTarget(d.runHost(run))
	if strings.TrimSpace(sshTarget) == "" {
		return ""
	}
	switch adapter {
	case "agy":
		remoteLog := fmt.Sprintf("$HOME/.dispatch/runs/%s/%s/%s", sanitizeSlug(run.Project), run.ID, agyLogFileName)
		script := fmt.Sprintf(
			`if [ -f %q ]; then printf '===LOG===\n'; cat %q; fi; DB="$HOME/.gemini/antigravity-cli/conversation_summaries.db"; if command -v sqlite3 >/dev/null 2>&1 && [ -f "$DB" ]; then printf '\n===DB===\n'; sqlite3 -readonly -separator "$(printf '\t')" "$DB" %s; fi`,
			remoteLog,
			remoteLog,
			shellQuoteArg(agySummarySQL),
		)
		out, err := d.runRemoteScript(ctx, sshTarget, script)
		if err != nil || len(out) == 0 {
			return ""
		}
		raw := string(out)
		logPart, dbPart, _ := strings.Cut(raw, "===DB===")
		if sid := parseAgyLogSessionID(logPart); sid != "" && !exclude[sid] {
			return sid
		}
		if strings.TrimSpace(run.WorktreePath) == "" || strings.TrimSpace(dbPart) == "" {
			return ""
		}
		return matchAgySummaryRows(dbPart, []string{filepath.Clean(run.WorktreePath)}, startedAt, exclude)

	case "codex":
		if strings.TrimSpace(run.WorktreePath) == "" {
			return ""
		}
		codexHomeExpr := expandRemoteHomeExpr(d.harnesses.CodexHomeRaw(run.Harness))
		script := fmt.Sprintf(
			`SDIR=%s"/sessions"; if [ -d "$SDIR" ]; then find "$SDIR" -type f -name 'rollout-*.jsonl' 2>/dev/null | sort -r | head -n 30 | while IFS= read -r f; do head -n 1 "$f" 2>/dev/null; done; fi`,
			codexHomeExpr,
		)
		out, err := d.runRemoteScript(ctx, sshTarget, script)
		if err != nil || len(out) == 0 {
			return ""
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return matchCodexRolloutHeaders(lines, []string{filepath.Clean(run.WorktreePath)}, startedAt, exclude)

	default:
		return ""
	}
}

func (d *Daemon) runRemoteScript(ctx context.Context, sshTarget, script string) ([]byte, error) {
	out, _, err := d.runner.Run(ctx, "", "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2", sshTarget, "sh", "-lc", shellQuoteArg(script))
	return out, err
}

func shellQuoteArg(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func expandRemoteHomeExpr(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" || trimmed == "~" {
		return `"$HOME"`
	}
	if strings.HasPrefix(trimmed, "~/") {
		return `"$HOME/"` + shellQuoteArg(strings.TrimPrefix(trimmed, "~/"))
	}
	return shellQuoteArg(trimmed)
}

func localWorktreeCandidates(worktreePath string) []string {
	clean := filepath.Clean(strings.TrimSpace(worktreePath))
	if clean == "" || clean == "." {
		return nil
	}
	out := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		rc := filepath.Clean(resolved)
		if rc != "" && rc != clean {
			out = append(out, rc)
		}
	}
	if strings.HasPrefix(clean, "/private/") {
		alt := strings.TrimPrefix(clean, "/private")
		if alt != "" && alt != clean {
			out = append(out, alt)
		}
	} else if strings.HasPrefix(clean, "/var/") || strings.HasPrefix(clean, "/tmp/") {
		out = append(out, "/private"+clean)
	}
	return out
}

func pathMatchesAny(candidate string, targets []string) bool {
	c := filepath.Clean(strings.TrimSpace(candidate))
	if c == "" {
		return false
	}
	for _, t := range targets {
		if c == t {
			return true
		}
	}
	return false
}

func parseAgyLogSessionID(logContent string) string {
	matches := agyLogSessionPattern.FindAllStringSubmatch(logContent, -1)
	if len(matches) == 0 {
		return ""
	}
	return strings.TrimSpace(matches[len(matches)-1][1])
}

func parseFlexibleTimestamp(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999-07:00",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts.UTC(), true
		}
	}
	return time.Time{}, false
}

func matchAgySummaryRows(tsv string, worktreePaths []string, startedAt time.Time, exclude map[string]bool) string {
	if len(worktreePaths) == 0 {
		return ""
	}
	var bestID string
	var bestTime time.Time
	cutoff := startedAt.Add(-sessionStartSkewAllowance)

	for _, rawLine := range strings.Split(tsv, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		convID := strings.TrimSpace(parts[0])
		if convID == "" || exclude[convID] {
			continue
		}
		var uris []string
		if err := json.Unmarshal([]byte(parts[1]), &uris); err != nil {
			continue
		}
		matched := false
		for _, rawURI := range uris {
			p := fileURIToPath(rawURI)
			if pathMatchesAny(p, worktreePaths) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		ts, ok := parseFlexibleTimestamp(parts[2])
		if !startedAt.IsZero() && ok && ts.Before(cutoff) {
			continue
		}
		if bestID == "" || (ok && ts.After(bestTime)) {
			bestID = convID
			bestTime = ts
		}
	}
	return bestID
}

func fileURIToPath(rawURI string) string {
	trimmed := strings.TrimSpace(rawURI)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "file://") {
		if u, err := url.Parse(trimmed); err == nil && u.Path != "" {
			return filepath.Clean(u.Path)
		}
		return filepath.Clean(strings.TrimPrefix(trimmed, "file://"))
	}
	return filepath.Clean(trimmed)
}

func readLocalCodexRolloutHeaders(sessionsDir string, startedAt time.Time) []string {
	cutoff := time.Time{}
	if !startedAt.IsZero() {
		cutoff = startedAt.Add(-sessionStartSkewAllowance)
	}
	var lines []string
	collectCodexRolloutHeaders(sessionsDir, cutoff, &lines)
	return lines
}

func collectCodexRolloutHeaders(dir string, cutoff time.Time, lines *[]string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		fullPath := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			collectCodexRolloutHeaders(fullPath, cutoff, lines)
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		if !cutoff.IsZero() {
			if fi, serr := entry.Info(); serr == nil && fi.ModTime().Before(cutoff) {
				continue
			}
		}
		if line := readFirstLine(fullPath); line != "" {
			*lines = append(*lines, line)
		}
	}
}

func readFirstLine(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
	if scanner.Scan() {
		return strings.TrimSpace(scanner.Text())
	}
	return ""
}

func matchCodexRolloutHeaders(lines []string, worktreePaths []string, startedAt time.Time, exclude map[string]bool) string {
	if len(worktreePaths) == 0 {
		return ""
	}
	var bestID string
	var bestTime time.Time
	cutoff := startedAt.Add(-sessionStartSkewAllowance)

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var rec struct {
			Timestamp string `json:"timestamp"`
			Type      string `json:"type"`
			Payload   struct {
				ID        string `json:"id"`
				SessionID string `json:"session_id"`
				Timestamp string `json:"timestamp"`
				Cwd       string `json:"cwd"`
			} `json:"payload"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec.Type != "" && rec.Type != "session_meta" {
			continue
		}
		sid := strings.TrimSpace(rec.Payload.SessionID)
		if sid == "" {
			sid = strings.TrimSpace(rec.Payload.ID)
		}
		if sid == "" || exclude[sid] {
			continue
		}
		if !pathMatchesAny(rec.Payload.Cwd, worktreePaths) {
			continue
		}
		tsRaw := rec.Payload.Timestamp
		if tsRaw == "" {
			tsRaw = rec.Timestamp
		}
		ts, ok := parseFlexibleTimestamp(tsRaw)
		if !startedAt.IsZero() && ok && ts.Before(cutoff) {
			continue
		}
		if bestID == "" || (ok && ts.After(bestTime)) {
			bestID = sid
			bestTime = ts
		}
	}
	return bestID
}
