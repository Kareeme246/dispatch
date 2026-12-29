package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/hosts"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/spf13/cobra"
)

func (a *app) newHostCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "host",
		Short:   "Manage the machines dispatch knows about",
		Example: "dispatch host ls\ndispatch host register worker1 ssh://worker1.local --setup-rex --add-monitor\ndispatch host sync",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}

	var lsFields string
	lsCmd := &cobra.Command{
		Use:     "ls",
		Short:   "List local and remote execution hosts",
		Example: "dispatch host ls\ndispatch host ls --fields alias,verdict,cpuPct,memPct\ndispatch host ls --json",
		Args:    exactArgs(0, "dispatch host ls accepts no arguments", "Run 'dispatch host ls'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}

			var hostList []model.HostMetrics
			snapCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			if snap, err := a.client.Snapshot(snapCtx); err == nil && len(snap.Hosts) > 0 {
				hostList = snap.Hosts
			}
			cancel()

			if len(hostList) == 0 {
				activeByHost := make(map[string]int)
				if active, err := a.store.ListActiveRuns(); err == nil {
					for _, r := range active {
						h := strings.TrimSpace(r.AssignedHost)
						if h == "" {
							h = "local"
						}
						activeByHost[h]++
					}
				}
				var resSnap *model.ResourceSnapshot
				resCtx, resCancel := context.WithTimeout(ctx, 2*time.Second)
				if s, err := a.resources.Snapshot(resCtx); err == nil {
					resSnap = s
				}
				resCancel()
				hostList = a.hosts.ListAll(ctx, resSnap, activeByHost)
			}

			if a.jsonOut {
				return a.writeJSON(hostList)
			}

			allCols := []string{"alias", "host", "link", "verdict", "cpuPct", "memPct", "activeRuns", "rexHost", "sandbox", "reason"}
			allRows := make([][]string, 0, len(hostList))
			for _, h := range hostList {
				allRows = append(allRows, []string{
					h.Alias,
					h.Host,
					h.Link,
					h.Verdict,
					formatPct(h.CPUPct),
					formatPct(h.MemPct),
					strconv.Itoa(h.ActiveRuns),
					h.RexHost,
					h.SandboxLabel(),
					h.Reason,
				})
			}
			cols, rows, err := axi.FilterColumns(allCols, allRows, lsFields)
			if err != nil {
				return usageError(err.Error(),
					"Run 'dispatch host ls --fields alias,verdict,cpuPct,memPct,activeRuns'",
					"Run 'dispatch host ls' to show all fields",
				)
			}

			doc := axi.NewDoc().
				Table("hosts", cols, rows).
				Help(hostHints(hostList)...)
			return a.writeDoc(doc)
		},
	}
	lsCmd.Flags().StringVar(&lsFields, "fields", "", "Comma-separated columns (alias,host,link,verdict,cpuPct,memPct,activeRuns,rexHost,sandbox,reason)")

	var (
		regEndpoint     string
		regAddress      string
		regUser         string
		regPort         int
		regProjectsRoot string
		regSetupRex     bool
		regAddMonitor   bool
		regSkipProbe    bool
	)
	registerCmd := &cobra.Command{
		Use:     "register <alias> [endpoint]",
		Short:   "Register a host; set it up as a server afterwards",
		Example: "dispatch host register worker1 ssh://worker1.local --setup-rex --add-monitor\ndispatch host register gpu1 --endpoint ssh://dev@gpu1.local --projects-root /srv/repos --skip-probe",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 {
				return usageError(
					"missing required argument <alias>",
					"Run 'dispatch host register worker1 ssh://worker1.local --setup-rex --add-monitor'",
					"Run 'dispatch host ls' to view configured hosts",
				)
			}
			if len(args) > 2 {
				return usageError(
					fmt.Sprintf("too many arguments for %s (expected 1-2, got %d)", cmd.CommandPath(), len(args)),
					"Run 'dispatch host register worker1 ssh://worker1.local --setup-rex --add-monitor'",
				)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			alias := strings.TrimSpace(args[0])
			if strings.EqualFold(alias, "local") || strings.EqualFold(alias, "auto") {
				return usageError(
					fmt.Sprintf("host alias %q is reserved", alias),
					"Run 'dispatch host register worker1 ssh://worker1.local --setup-rex --add-monitor' with a non-reserved alias",
					"Run 'dispatch host ls' to view existing hosts",
				)
			}

			posEndpoint := ""
			if len(args) > 1 {
				posEndpoint = strings.TrimSpace(args[1])
			}
			endpoint := firstNonEmptyStr(regEndpoint, posEndpoint)

			req := hosts.RegisterRequest{
				Alias:        alias,
				Transport:    "rex",
				Address:      regAddress,
				User:         regUser,
				Port:         regPort,
				RexEndpoint:  endpoint,
				ProjectsRoot: regProjectsRoot,
				SetupRex:     regSetupRex,
				AddMonitor:   regAddMonitor,
				SkipProbe:    regSkipProbe,
			}
			res, err := a.hosts.Register(ctx, req)
			if err != nil {
				return runtimeError(err,
					"Run 'dispatch host ls' to inspect configured hosts",
					"Run 'dispatch host register worker1 ssh://worker1.local --setup-rex --add-monitor' to register and install Rex Server",
				)
			}

			if a.jsonOut {
				return a.writeJSON(res)
			}

			fields := [][2]any{
				{"alias", res.Host.Alias},
				{"transport", res.Host.Transport},
				{"ssh", res.Host.SSH},
				{"rex_host", res.Host.RexHost},
				{"resource_host", res.Host.ResourceHost},
				{"reachable", res.Reachable},
				{"rex_registered", res.RexRegistered},
				{"rex_installed", res.RexInstalled},
				{"monitor_added", res.MonitorAdded},
				{"treehouse_installed", res.TreehouseInstalled},
			}
			if res.Host.ProjectsRoot != "" {
				fields = append(fields, [2]any{"projects_root", res.Host.ProjectsRoot})
			}

			doc := axi.NewDoc().Object("host", fields)
			if len(res.Harnesses) > 0 {
				doc.List("harnesses", res.Harnesses)
			}
			if len(res.Warnings) > 0 {
				doc.List("warnings", res.Warnings)
			}
			doc.Help(
				fmt.Sprintf("Run 'dispatch server setup %s' next, so this host can run agents", res.Host.Alias),
				"Run 'dispatch host ls' to view all hosts and readiness",
			)
			return a.writeDoc(doc)
		},
	}
	registerCmd.Flags().StringVar(&regEndpoint, "endpoint", "", "Rex endpoint URI or host address (e.g. ssh://worker1.local)")
	registerCmd.Flags().StringVar(&regAddress, "address", "", "Hostname or IP address")
	registerCmd.Flags().StringVar(&regUser, "user", "", "SSH username")
	registerCmd.Flags().IntVar(&regPort, "port", 0, "SSH port (0 uses default)")
	registerCmd.Flags().StringVar(&regProjectsRoot, "projects-root", "", "Default root directory for repositories on this host")
	registerCmd.Flags().BoolVar(&regSetupRex, "setup-rex", false, "Install rex server on the remote host if missing")
	registerCmd.Flags().BoolVar(&regAddMonitor, "add-monitor", false, "Register host with resource-monitor-axi")
	registerCmd.Flags().BoolVar(&regSkipProbe, "skip-probe", false, "Skip SSH connectivity and tool probing")

	removeCmd := &cobra.Command{
		Use:     "remove <alias>",
		Short:   "Remove a configured remote host",
		Example: "dispatch host remove worker1",
		Args: exactArgs(1, "missing required argument <alias>",
			"Run 'dispatch host ls' to list configured hosts",
			"Run 'dispatch host remove <alias>' to remove a host",
		),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			if hc, known := a.hosts.Find(args[0]); known && hc.Server {
				return runtimeError(fmt.Errorf("%s is a server", hc.Alias),
					fmt.Sprintf("Run 'dispatch server remove %s' first", hc.Alias),
				)
			}
			if err := a.hosts.Remove(args[0]); err != nil {
				return runtimeError(err,
					"Run 'dispatch host ls' to list configured hosts",
				)
			}
			payload := map[string]any{"removed": args[0]}
			doc := axi.NewDoc().
				KV("removed", args[0]).
				Help(
					"Run 'dispatch host ls' to view remaining hosts",
					"Run 'dispatch host register worker1 ssh://worker1.local --setup-rex --add-monitor' to add a host",
				)
			return a.writeOutput(payload, doc)
		},
	}

	syncCmd := &cobra.Command{
		Use:     "sync",
		Short:   "Import hosts from rex and resource-monitor-axi into config",
		Example: "dispatch host sync\ndispatch host sync --json",
		Args:    exactArgs(0, "dispatch host sync accepts no arguments", "Run 'dispatch host sync'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			added, err := a.hosts.Sync(ctx)
			if err != nil {
				return runtimeError(err,
					"Run 'dispatch host ls' to view current hosts",
					"Run 'dispatch doctor' to check rex and resource-monitor-axi",
				)
			}
			if a.jsonOut {
				return a.writeJSON(added)
			}
			rows := make([][]string, 0, len(added))
			for _, h := range added {
				rows = append(rows, []string{
					h.Alias,
					h.Transport,
					h.SSH,
					h.RexHost,
					h.ResourceHost,
				})
			}
			doc := axi.NewDoc().
				Table("synced", []string{"alias", "transport", "ssh", "rex_host", "resource_host"}, rows).
				Help(
					"Run 'dispatch host ls' to inspect all hosts",
					"Run 'dispatch host register worker1 ssh://worker1.local --setup-rex --add-monitor' to register a remote host",
				)
			return a.writeDoc(doc)
		},
	}

	cmd.AddCommand(lsCmd, registerCmd, removeCmd, syncCmd)
	return cmd
}

func hostHints(list []model.HostMetrics) []string {
	hints := make([]string, 0, 3)
	for _, h := range list {
		if h.Link == model.LinkNotSetUp {
			hints = append(hints, fmt.Sprintf("Run 'dispatch server setup %s' to let %s run agents", h.Alias, h.Alias))
			break
		}
	}
	return append(hints,
		"Run 'dispatch host register worker1 ssh://worker1.local --setup-rex --add-monitor' to register a remote host",
		"Run 'dispatch host sync' to import hosts from rex and resource-monitor-axi",
	)
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
