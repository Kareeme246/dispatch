package cli

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/tools"
	"github.com/spf13/cobra"
)

const doctorRemotePathExport = `export PATH="$HOME/.local/bin:$HOME/go/bin:/opt/homebrew/bin:$PATH"`

type homePayload struct {
	Bin         string              `json:"bin"`
	Description string              `json:"description"`
	Daemon      model.DaemonStatus  `json:"daemon"`
	Projects    []model.Project     `json:"projects"`
	Runs        []model.Run         `json:"runs"`
	History     int                 `json:"history_runs"`
	Hosts       []model.HostMetrics `json:"hosts"`
	Update      *tools.UpdateNotice `json:"update,omitempty"`
	Help        []string            `json:"help"`
}

func (a *app) runHome(ctx context.Context) error {
	if err := a.initRuntime(); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	projects, err := a.store.ListProjects()
	if err != nil {
		return runtimeError(fmt.Errorf("list projects: %w", err),
			"Run 'dispatch doctor' to verify local state",
		)
	}

	var daemonStatus model.DaemonStatus
	var runs []model.Run
	var hostList []model.HostMetrics

	snapCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	if snap, serr := a.client.Snapshot(snapCtx); serr == nil {
		daemonStatus = snap.Daemon
		runs = snap.Runs
		hostList = snap.Hosts
	} else {
		allRuns, rerr := a.store.ListRuns(store.RunFilter{Limit: 25})
		if rerr == nil {
			runs = allRuns
		}
		activeCount := 0
		queuedCount := 0
		activeByHost := make(map[string]int)
		if activeRuns, aerr := a.store.ListActiveRuns(); aerr == nil {
			activeCount = len(activeRuns)
			for _, r := range activeRuns {
				h := strings.TrimSpace(r.AssignedHost)
				if h == "" {
					h = "local"
				}
				activeByHost[h]++
			}
		}
		if queuedRuns, qerr := a.store.ListQueuedRuns(); qerr == nil {
			queuedCount = len(queuedRuns)
		}
		daemonStatus = model.DaemonStatus{
			Running:    false,
			PID:        0,
			SocketPath: a.cfg.SocketPath(),
			ActiveRuns: activeCount,
			QueuedRuns: queuedCount,
		}
		var resSnap *model.ResourceSnapshot
		resCtx, resCancel := context.WithTimeout(ctx, 2*time.Second)
		if s, rerr := a.resources.Snapshot(resCtx); rerr == nil {
			resSnap = s
		}
		resCancel()
		hostList = a.hosts.ListAll(ctx, resSnap, activeByHost)
	}

	if len(hostList) == 0 {
		hostList = a.hosts.ListAll(ctx, nil, map[string]int{})
	}
	if projects == nil {
		projects = []model.Project{}
	}
	historyCount := len(runs)
	runs = selectRunScope(runs, "", false, false)
	historyCount -= len(runs)

	hints := []string{
		"Run 'dispatch' in a terminal to open the TUI, or 'dispatch --headless' / 'dispatch status' for the dashboard",
	}
	if len(projects) == 0 {
		hints = append(hints,
			"Run 'dispatch project add /path/to/repo' to register your first project",
			"Run 'dispatch doctor' to verify required tools and harnesses",
		)
	} else {
		firstProj := projects[0].Name
		hints = append(hints,
			fmt.Sprintf("Run 'dispatch issue ls --project %s' to browse open issues", firstProj),
			fmt.Sprintf("Run 'dispatch run start --project %s --issue <source>:<id> --harness claude' to dispatch an agent", firstProj),
		)
	}
	if historyCount > 0 {
		hints = append(hints, "Run 'dispatch run ls --history' to see finished, failed and cancelled runs")
	}
	if !daemonStatus.Running {
		hints = append(hints, "Run 'dispatch daemon start' to start the background scheduler")
	}
	updateNotice := a.cachedUpdateNotice()
	if uh := formatUpdateHint(updateNotice); uh != "" {
		hints = append(hints, uh)
	}

	desc := "Dispatch coding agents across hosts, worktrees, and issue trackers."
	binPath := axi.BinaryPath()

	if a.jsonOut {
		return a.writeJSON(homePayload{
			Bin:         binPath,
			Description: desc,
			Daemon:      daemonStatus,
			Projects:    projects,
			Runs:        runs,
			History:     historyCount,
			Hosts:       hostList,
			Update:      updateNotice,
			Help:        hints,
		})
	}

	doc := axi.NewDoc()
	doc.KV("bin", binPath)
	doc.KV("description", desc)
	doc.Object("daemon", [][2]any{
		{"running", daemonStatus.Running},
		{"pid", daemonStatus.PID},
		{"active_runs", daemonStatus.ActiveRuns},
		{"queued_runs", daemonStatus.QueuedRuns},
		{"history_runs", historyCount},
	})

	projRows := make([][]string, 0, len(projects))
	for _, p := range projects {
		projRows = append(projRows, []string{
			p.Name,
			p.RepoSlug(),
			axi.CollapseHome(p.LocalPath),
		})
	}
	doc.Table("projects", []string{"name", "repo", "path"}, projRows)

	runRows := make([][]string, 0, len(runs))
	for _, r := range runs {
		host := r.AssignedHost
		if host == "" {
			host = r.RequestedHost
		}
		runRows = append(runRows, []string{
			r.ID,
			r.Project,
			r.IssueID,
			string(r.Task),
			r.Harness,
			host,
			string(r.Priority),
			string(r.Status),
			r.StatusMsg,
			prLabel(r),
		})
	}
	doc.Table("runs", []string{"id", "project", "issue", "task", "harness", "host", "priority", "status", "msg", "pr"}, runRows)

	hostRows := make([][]string, 0, len(hostList))
	for _, h := range hostList {
		hostRows = append(hostRows, []string{
			h.Alias,
			h.Verdict,
			formatPct(h.CPUPct),
			formatPct(h.MemPct),
			strconv.Itoa(h.ActiveRuns),
			h.Reason,
		})
	}
	doc.Table("hosts", []string{"alias", "verdict", "cpuPct", "memPct", "activeRuns", "reason"}, hostRows)
	doc.Help(hints...)

	return a.writeDoc(doc)
}

func (a *app) newStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "status",
		Short:   "Print the AXI workspace dashboard",
		Example: "dispatch status\ndispatch status --json",
		Args:    exactArgs(0, "dispatch status accepts no arguments", "Run 'dispatch status' to view the workspace dashboard"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runHome(cmd.Context())
		},
	}
}

func (a *app) newTUICmd() *cobra.Command {
	return &cobra.Command{
		Use:     "tui",
		Short:   "Launch the interactive TUI",
		Example: "dispatch tui",
		Args:    exactArgs(0, "dispatch tui accepts no arguments", "Run 'dispatch tui' to launch the interactive TUI"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runTUI(cmd.Context())
		},
	}
}

func (a *app) runTUI(ctx context.Context) error {
	if err := a.initRuntime(); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if a.opts.LaunchTUI == nil {
		return runtimeError(fmt.Errorf("interactive TUI launcher is not configured"),
			"Run 'dispatch --headless' or 'dispatch status' to view the live AXI dashboard",
			"Run 'dispatch run ls' to inspect agent runs",
		)
	}
	a.ensureDaemonBestEffort(ctx)
	if err := a.opts.LaunchTUI(a.cfg, a.store, a.runner, a.client); err != nil {
		return runtimeError(err,
			"Run 'dispatch --headless' or 'dispatch status' to view the live AXI dashboard",
			"Run 'dispatch doctor' to check your environment",
		)
	}
	return nil
}

func (a *app) newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "version",
		Short:   "Print dispatch version",
		Example: "dispatch version\ndispatch version --json",
		Args:    exactArgs(0, "dispatch version accepts no arguments", "Run 'dispatch version'"),
		RunE: func(_ *cobra.Command, _ []string) error {
			return a.runVersion()
		},
	}
}

type doctorToolStatus struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Required    bool   `json:"required"`
	Path        string `json:"path,omitempty"`
	InstallHint string `json:"install_hint,omitempty"`
}

type doctorReport struct {
	OK         bool                  `json:"ok"`
	Host       string                `json:"host"`
	Role       string                `json:"role"`
	SSH        string                `json:"ssh,omitempty"`
	Reachable  bool                  `json:"reachable"`
	Error      string                `json:"error,omitempty"`
	Link       string                `json:"link,omitempty"`
	Tools      []doctorToolStatus    `json:"tools"`
	Harnesses  []harness.HarnessInfo `json:"harnesses"`
	Connectors []connectorStatus     `json:"connectors,omitempty"`
	Sandboxes  []model.SandboxStatus `json:"sandboxes,omitempty"`
	Daemon     *model.DaemonStatus   `json:"daemon,omitempty"`
	Hints      []string              `json:"hints"`
}

type doctorAllReport struct {
	OK    bool           `json:"ok"`
	Hosts []doctorReport `json:"hosts"`
	Hints []string       `json:"hints"`
}

func (a *app) newDoctorCmd() *cobra.Command {
	var (
		hostFlag string
		allFlag  bool
	)
	cmd := &cobra.Command{
		Use:     "doctor",
		Short:   "Check required tools and harnesses here or on another host",
		Example: "dispatch doctor\ndispatch doctor --host worker1\ndispatch doctor --all\ndispatch doctor --json",
		Args:    exactArgs(0, "dispatch doctor accepts no arguments", "Run 'dispatch doctor'", "Run 'dispatch doctor --host <alias>'", "Run 'dispatch doctor --all'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}

			targetHost := strings.TrimSpace(hostFlag)
			if targetHost != "" && allFlag {
				return usageError(
					"cannot combine --host and --all",
					"Run 'dispatch doctor --host <alias>' to inspect one host",
					"Run 'dispatch doctor --all' to inspect this machine and every configured host",
				)
			}

			if allFlag {
				return a.runDoctorAll(ctx)
			}

			var report doctorReport
			if targetHost == "" || strings.EqualFold(targetHost, "local") {
				report = a.inspectLocalOrchestrator(ctx)
			} else {
				report = a.withLink(ctx, a.inspectRemoteWorker(ctx, targetHost))
			}
			return a.writeDoctorReport(report)
		},
	}
	cmd.Flags().StringVar(&hostFlag, "host", "", "Host alias to check over SSH")
	cmd.Flags().BoolVar(&allFlag, "all", false, "Inspect this machine and every configured host")
	return cmd
}

func (a *app) inspectLocalOrchestrator(ctx context.Context) doctorReport {
	specs := []struct {
		name     string
		required bool
		hint     string
	}{
		{
			name:     "rex",
			required: true,
			hint:     "Install rex and ensure 'rex' is in PATH (required to spawn, monitor, and forward agent terminal sessions)",
		},
		{
			name:     "treehouse",
			required: true,
			hint:     "Install treehouse and ensure 'treehouse' is in PATH (required for local runs and isolated git worktree leases)",
		},
		{
			name:     "gh-axi",
			required: true,
			hint:     "Install gh-axi and ensure 'gh-axi' is in PATH (required for GitHub issues and PRs)",
		},
		{
			name:     "resource-monitor-axi",
			required: false,
			hint:     "Install resource-monitor-axi and ensure it is in PATH (optional, only used on the master; lets it pick the least busy host)",
		},
		{
			name:     "lavish-axi",
			required: false,
			hint:     "Install lavish-axi or use 'npx -y lavish-axi' (optional, needed for Lavish design boards)",
		},
		{
			name:     "no-mistakes",
			required: false,
			hint:     "Install no-mistakes and ensure it is in PATH (optional, needed for adversarial delivery)",
		},
	}

	tools := make([]doctorToolStatus, 0, len(specs))
	hints := make([]string, 0)
	allRequiredOK := true

	for _, sp := range specs {
		path, err := a.runner.LookPath(sp.name)
		if err == nil {
			tools = append(tools, doctorToolStatus{
				Name:     sp.name,
				Status:   "ok",
				Required: sp.required,
				Path:     axi.CollapseHome(path),
			})
		} else {
			status := "optional_missing"
			if sp.required {
				status = "missing"
				allRequiredOK = false
			}
			tools = append(tools, doctorToolStatus{
				Name:        sp.name,
				Status:      status,
				Required:    sp.required,
				InstallHint: sp.hint,
			})
			hints = append(hints, sp.hint)
		}
	}

	detectedHarnesses := a.harnesses.DetectLocal(ctx)
	installedHarnessCount := 0
	for _, h := range detectedHarnesses {
		if h.Installed {
			installedHarnessCount++
		}
	}
	if installedHarnessCount == 0 {
		allRequiredOK = false
		hints = append(hints, "Install at least one coding agent harness (claude, agy, codex, pi, or opencode) and ensure it is in PATH")
	}

	daemonStatus := model.DaemonStatus{
		Running:    false,
		SocketPath: a.cfg.SocketPath(),
	}
	if st, serr := a.client.Status(ctx); serr == nil {
		daemonStatus = st
	}
	if !daemonStatus.Running {
		hints = append(hints, "Run 'dispatch daemon start' to start the background scheduler daemon")
	}
	if len(hints) == 0 {
		hints = append(hints,
			"Run 'dispatch' in a terminal to open the TUI, or 'dispatch status' for the dashboard",
			"Run 'dispatch project ls' to view registered projects",
		)
	}

	sandboxes, sandboxHints := a.localSandboxes(ctx)
	hints = append(hints, sandboxHints...)
	connectors := a.connectorReadiness()
	for _, c := range connectors {
		if c.Kind == "external" && c.Status != "ready" {
			hints = append(hints, fmt.Sprintf("Connector %s: %s", c.Name, c.Note))
		}
	}
	hints = append(hints, a.issues.Problems()...)
	if uh := formatUpdateHint(a.cachedUpdateNotice()); uh != "" {
		hints = append(hints, uh)
	}

	return doctorReport{
		OK:         allRequiredOK,
		Host:       "local",
		Role:       a.role(),
		Reachable:  true,
		Tools:      tools,
		Harnesses:  detectedHarnesses,
		Connectors: connectors,
		Sandboxes:  sandboxes,
		Daemon:     &daemonStatus,
		Hints:      hints,
	}
}

func (a *app) inspectRemoteWorker(ctx context.Context, alias string) doctorReport {
	sshTarget, rexHost := a.hosts.ResolveSSHTarget(ctx, alias)
	if sshTarget == "" {
		sshTarget = alias
	}
	if rexHost == "" {
		rexHost = alias
	}

	workerSpecs := []struct {
		name          string
		required      bool
		missingStatus string
		hint          string
	}{
		{
			name:          "rex",
			required:      true,
			missingStatus: "missing",
			hint:          fmt.Sprintf("Install rex on %s (required for Rex Server remote execution and port forwarding; run 'rex server install ssh://%s')", alias, sshTarget),
		},
		{
			name:          "treehouse",
			required:      true,
			missingStatus: "missing",
			hint:          fmt.Sprintf("Install treehouse on %s (required for isolated git worktrees on worker)", alias),
		},
		{
			name:          "gh",
			required:      true,
			missingStatus: "missing",
			hint:          fmt.Sprintf("Install gh on %s and sign in with 'gh auth login' (a server checks its own pull requests)", alias),
		},
		{
			name:          "gh-axi",
			required:      false,
			missingStatus: "recommended_missing",
			hint:          fmt.Sprintf("Install gh-axi on %s (recommended for remote PR creation and GitHub operations)", alias),
		},
		{
			name:          "lavish-axi",
			required:      false,
			missingStatus: "optional_missing",
			hint:          fmt.Sprintf("Install lavish-axi on %s if dispatching Lavish design boards there (proxied locally via 'rex -S %s forward open' or 'dispatch run proxy <run-id>')", alias, rexHost),
		},
		{
			name:          "no-mistakes",
			required:      false,
			missingStatus: "optional_missing",
			hint:          fmt.Sprintf("Install no-mistakes on %s for adversarial review delivery", alias),
		},
	}

	harnessSpecs := a.orderedDoctorHarnesses()
	checks := make([]string, 0, len(workerSpecs)+len(harnessSpecs))
	for _, sp := range workerSpecs {
		checks = append(checks, fmt.Sprintf(
			`if p=$(command -v %s 2>/dev/null); then printf "tool:%s=%%s\n" "$p"; %s; else printf "tool:%s=\n"; fi`,
			doctorShellArg(sp.name),
			sp.name,
			doctorStartupProbe("broken-tool:"+sp.name),
			sp.name,
		))
	}
	for _, hs := range harnessSpecs {
		checks = append(checks, fmt.Sprintf(
			`if p=$(command -v %s 2>/dev/null); then printf "harness:%s=%%s\n" "$p"; %s; else printf "harness:%s=\n"; fi`,
			doctorShellArg(hs.Binary),
			hs.Name,
			doctorStartupProbe("broken-harness:"+hs.Name),
			hs.Name,
		))
	}

	remoteScript := doctorRemotePathExport + "; " + strings.Join(checks, "; ")
	stdout, stderr, err := a.runner.Run(
		ctx,
		"",
		"ssh",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=5",
		sshTarget,
		"sh", "-lc", doctorShellQuote(remoteScript),
	)
	if err != nil {
		errMsg := strings.TrimSpace(string(stderr))
		if errMsg == "" {
			errMsg = err.Error()
		}
		return doctorReport{
			OK:        false,
			Host:      alias,
			Role:      "host",
			SSH:       sshTarget,
			Reachable: false,
			Error:     errMsg,
			Tools:     []doctorToolStatus{},
			Harnesses: []harness.HarnessInfo{},
			Hints: []string{
				fmt.Sprintf("Verify SSH connectivity to %s with 'ssh %s'", alias, sshTarget),
				"Run 'dispatch host ls' to check configured host addresses",
			},
		}
	}

	toolPaths := make(map[string]string, len(workerSpecs))
	harnessFound := make(map[string]bool, len(harnessSpecs))
	brokenTools := make(map[string]string)
	brokenHarnesses := make(map[string]string)
	for _, line := range strings.Split(string(stdout), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if name, ok := strings.CutPrefix(key, "broken-tool:"); ok {
			brokenTools[name] = val
			continue
		}
		if name, ok := strings.CutPrefix(key, "broken-harness:"); ok {
			brokenHarnesses[name] = val
			continue
		}
		if name, ok := strings.CutPrefix(key, "tool:"); ok {
			toolPaths[name] = val
			continue
		}
		if name, ok := strings.CutPrefix(key, "harness:"); ok {
			harnessFound[name] = val != "" && val != "0"
		}
	}

	tools := make([]doctorToolStatus, 0, len(workerSpecs)+1)
	hints := make([]string, 0)
	allRequiredOK := true

	for _, sp := range workerSpecs {
		rawVal := toolPaths[sp.name]
		if reason, broken := brokenTools[sp.name]; broken && rawVal != "" {
			if sp.required {
				allRequiredOK = false
			}
			hint := fmt.Sprintf("%s on %s is installed at %s but fails to start: %s", sp.name, alias, rawVal, reason)
			tools = append(tools, doctorToolStatus{
				Name:        sp.name,
				Status:      "broken",
				Required:    sp.required,
				Path:        rawVal,
				InstallHint: hint,
			})
			hints = append(hints, hint)
		} else if rawVal != "" && rawVal != "0" {
			path := rawVal
			if path == "1" {
				path = ""
			}
			tools = append(tools, doctorToolStatus{
				Name:     sp.name,
				Status:   "ok",
				Required: sp.required,
				Path:     path,
			})
		} else {
			if sp.required {
				allRequiredOK = false
			}
			tools = append(tools, doctorToolStatus{
				Name:        sp.name,
				Status:      sp.missingStatus,
				Required:    sp.required,
				InstallHint: sp.hint,
			})
			hints = append(hints, sp.hint)
		}
	}

	tools = append(tools, doctorToolStatus{
		Name:        "resource-monitor-axi",
		Status:      "master_only",
		Required:    false,
		InstallHint: "Only used on the master",
	})

	detectedHarnesses := make([]harness.HarnessInfo, 0, len(harnessSpecs))
	installedHarnessCount := 0
	for _, hs := range harnessSpecs {
		installed := harnessFound[hs.Name]
		if reason, broken := brokenHarnesses[hs.Name]; broken && installed {
			installed = false
			hints = append(hints, fmt.Sprintf("Harness %s on %s is installed but fails to start: %s", hs.Name, alias, reason))
		}
		if installed {
			installedHarnessCount++
		}
		hs.Installed = installed
		detectedHarnesses = append(detectedHarnesses, hs)
	}
	if installedHarnessCount == 0 {
		allRequiredOK = false
		hints = append(hints, fmt.Sprintf("Install at least one coding agent harness (claude, agy, codex, pi, or opencode) on %s", alias))
	}
	if len(hints) == 0 {
		hints = append(hints,
			fmt.Sprintf("%s has everything it needs", alias),
			fmt.Sprintf("Use 'dispatch run proxy <run-id>' (or 'rex -S %s forward open <target>') to open remote boards or dev servers locally", rexHost),
		)
	}

	return doctorReport{
		OK:        allRequiredOK,
		Host:      alias,
		Role:      "host",
		SSH:       sshTarget,
		Reachable: true,
		Tools:     tools,
		Harnesses: detectedHarnesses,
		Hints:     hints,
	}
}

func doctorStartupProbe(key string) string {
	return fmt.Sprintf(
		`if ! out=$("$p" --help 2>&1 </dev/null); then printf "%s=%%s\n" "$(printf '%%s\n' "$out" | grep -v '^[[:space:]]*$' | head -n 1)"; fi`,
		key,
	)
}

func (a *app) role() string {
	if a.cfg.IsServer() {
		return config.RoleServer
	}
	return config.RoleMaster
}

func (a *app) withLink(ctx context.Context, report doctorReport) doctorReport {
	hc, known := a.hosts.Find(report.Host)
	if !known || !hc.Server {
		report.Link = model.LinkNotSetUp
		report.Hints = append(report.Hints, fmt.Sprintf("Run 'dispatch server setup %s' to let it run agents", report.Host))
		return report
	}
	report.Role, report.Link = config.RoleServer, "unknown"
	servers, err := a.client.ListServers(ctx)
	if err != nil {
		report.Hints = append(report.Hints, "Run 'dispatch daemon start' to connect to it")
		return report
	}
	for _, server := range servers {
		if server.Alias != hc.Alias {
			continue
		}
		report.Link, report.Sandboxes = server.Link, server.Sandboxes
		if server.Link != string(link.Ready) {
			report.OK = false
			report.Hints = append(report.Hints, strings.TrimSpace(fmt.Sprintf("The link to %s is %s. %s", hc.Alias, server.Link, server.LinkDetail)))
		}
	}
	return report
}

func (a *app) orderedDoctorHarnesses() []harness.HarnessInfo {
	known := []string{"claude", "agy", "codex", "pi", "opencode"}
	seen := make(map[string]bool, len(a.cfg.Harnesses))
	names := make([]string, 0, len(a.cfg.Harnesses))
	for _, name := range known {
		hc, ok := a.cfg.Harnesses[name]
		seen[name] = true
		if !ok || hc.Disabled {
			continue
		}
		names = append(names, name)
	}
	extras := make([]string, 0)
	for name, hc := range a.cfg.Harnesses {
		if seen[name] || hc.Disabled {
			continue
		}
		extras = append(extras, name)
	}
	sort.Strings(extras)
	names = append(names, extras...)

	out := make([]harness.HarnessInfo, 0, len(names))
	for _, name := range names {
		hc := a.cfg.Harnesses[name]
		bin := strings.TrimSpace(hc.Binary)
		if bin == "" {
			bin = name
		}
		out = append(out, harness.HarnessInfo{
			Name:         name,
			Binary:       bin,
			DefaultModel: hc.DefaultModel,
			Models:       append([]string(nil), hc.Models...),
			Efforts:      append([]string(nil), hc.Efforts...),
		})
	}
	return out
}

func (a *app) runDoctorAll(ctx context.Context) error {
	reports := make([]doctorReport, 0, 1+len(a.cfg.Hosts))
	reports = append(reports, a.inspectLocalOrchestrator(ctx))

	seen := map[string]bool{"local": true}
	for _, hc := range a.cfg.Hosts {
		alias := strings.TrimSpace(hc.Alias)
		key := strings.ToLower(alias)
		if alias == "" || seen[key] {
			continue
		}
		seen[key] = true
		reports = append(reports, a.withLink(ctx, a.inspectRemoteWorker(ctx, alias)))
	}

	allOK := true
	hints := make([]string, 0)
	for _, r := range reports {
		if !r.OK {
			allOK = false
		}
		for _, h := range r.Hints {
			if strings.HasPrefix(h, "Run 'dispatch' in a terminal") || strings.HasPrefix(h, "Run 'dispatch project ls'") || strings.HasSuffix(h, "has everything it needs") || strings.HasPrefix(h, "Use 'dispatch run proxy") {
				continue
			}
			hints = append(hints, fmt.Sprintf("[%s] %s", r.Host, h))
		}
	}
	if len(reports) == 1 {
		hints = append(hints, "Run 'dispatch host register worker1 ssh://worker1.local --setup-rex --add-monitor' to register a host")
	}
	if len(hints) == 0 {
		hints = append(hints,
			"Every host is healthy",
			"Run 'dispatch' in a terminal to open the TUI, or 'dispatch status' for the dashboard",
		)
	}

	payload := doctorAllReport{
		OK:    allOK,
		Hosts: reports,
		Hints: hints,
	}
	if a.jsonOut {
		return a.writeJSON(payload)
	}

	doc := axi.NewDoc()
	doc.KV("ok", payload.OK)

	hostRows := make([][]string, 0, len(reports))
	toolRows := make([][]string, 0)
	for _, r := range reports {
		missingReq := make([]string, 0)
		for _, t := range r.Tools {
			if t.Required && t.Status != "ok" {
				missingReq = append(missingReq, t.Name)
			}
			toolRows = append(toolRows, []string{
				r.Host,
				r.Role,
				t.Name,
				t.Status,
				strconv.FormatBool(t.Required),
				t.Path,
				t.InstallHint,
			})
		}
		installedHarnesses := make([]string, 0)
		for _, h := range r.Harnesses {
			if h.Installed {
				installedHarnesses = append(installedHarnesses, h.Name)
			}
		}
		hostRows = append(hostRows, []string{
			r.Host,
			r.Role,
			strconv.FormatBool(r.Reachable),
			strconv.FormatBool(r.OK),
			strings.Join(missingReq, " "),
			strings.Join(installedHarnesses, " "),
			r.Error,
		})
	}
	doc.Table("hosts", []string{"host", "role", "reachable", "ok", "missing_required", "harnesses", "error"}, hostRows)
	doc.Table("tools", []string{"host", "role", "name", "status", "required", "path", "hint"}, toolRows)
	doc.Help(hints...)
	return a.writeDoc(doc)
}

func (a *app) writeDoctorReport(report doctorReport) error {
	if a.jsonOut {
		return a.writeJSON(report)
	}

	doc := axi.NewDoc()
	doc.KV("ok", report.OK)
	doc.KV("host", report.Host)
	doc.KV("role", report.Role)
	if report.SSH != "" {
		doc.KV("ssh", report.SSH)
	}
	if report.SSH != "" {
		doc.KV("reachable", report.Reachable)
	}
	if report.Link != "" {
		doc.KV("link", report.Link)
	}
	if report.Error != "" {
		doc.KV("error", report.Error)
	}
	if report.Daemon != nil {
		doc.Object("daemon", [][2]any{
			{"running", report.Daemon.Running},
			{"pid", report.Daemon.PID},
			{"socket", axi.CollapseHome(report.Daemon.SocketPath)},
		})
	}

	toolRows := make([][]string, 0, len(report.Tools))
	for _, t := range report.Tools {
		toolRows = append(toolRows, []string{
			t.Name,
			t.Status,
			strconv.FormatBool(t.Required),
			t.Path,
			t.InstallHint,
		})
	}
	doc.Table("tools", []string{"name", "status", "required", "path", "hint"}, toolRows)

	harnessRows := make([][]string, 0, len(report.Harnesses))
	for _, h := range report.Harnesses {
		harnessRows = append(harnessRows, []string{
			h.Name,
			h.Binary,
			strconv.FormatBool(h.Installed),
			h.DefaultModel,
		})
	}
	doc.Table("harnesses", []string{"name", "binary", "installed", "default_model"}, harnessRows)
	if len(report.Connectors) > 0 {
		connectorRows := make([][]string, 0, len(report.Connectors))
		for _, c := range report.Connectors {
			connectorRows = append(connectorRows, []string{c.Name, c.Kind, c.Status, c.Note})
		}
		doc.Table("connectors", []string{"name", "kind", "status", "note"}, connectorRows)
	}
	addSandboxTable(doc, report.Sandboxes)
	doc.Help(report.Hints...)

	return a.writeDoc(doc)
}

func doctorShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func isSafeShellRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' || r == '/'
}

func doctorShellArg(s string) string {
	for _, r := range s {
		if !isSafeShellRune(r) {
			return doctorShellQuote(s)
		}
	}
	return s
}
