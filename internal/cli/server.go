package cli

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/hosts"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/spf13/cobra"
)

const linkReadyWait = 45 * time.Second

func (a *app) newServerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "server",
		Short:   "Set up and manage the machines that run agents for this one",
		Example: "dispatch server setup worker1\ndispatch server ls\ndispatch server update --all\ndispatch server remove worker1",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}
	cmd.AddCommand(a.newServerSetupCmd(), a.newServerLsCmd(), a.newServerUpdateCmd(), a.newServerRemoveCmd(), a.newServerJoinCmd(), a.newServerLeaveCmd())
	return cmd
}

func (a *app) initMaster(ctx context.Context) error {
	if err := a.initRuntime(); err != nil {
		return err
	}
	if a.cfg.IsServer() {
		return runtimeError(errors.New("this machine is a server itself"), "Run this command on its master")
	}
	if err := a.ensureDaemon(ctx); err != nil {
		return runtimeError(err, "Run 'dispatch daemon start' to start the background scheduler")
	}
	return nil
}

func (a *app) step(message string) {
	a.note(message + "...")
}

func (a *app) note(message string) {
	a.noteMu.Lock()
	defer a.noteMu.Unlock()
	_, _ = fmt.Fprintln(a.stderr, message)
}

func (a *app) newServerSetupCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "setup <host>",
		Short:   "Install dispatch on a host and let it run agents for this machine",
		Example: "dispatch server setup worker1\ndispatch server setup worker1 --json",
		Args: exactArgs(1, "missing required argument <host>",
			"Run 'dispatch host ls' to list known hosts",
			"Run 'dispatch server setup worker1' to set one up",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, release := a.interruptible(cmd.Context())
			defer release()
			if err := a.initMaster(ctx); err != nil {
				return err
			}
			name := strings.TrimSpace(args[0])
			if name == "" || strings.EqualFold(name, "local") || strings.EqualFold(name, "auto") {
				return usageError(fmt.Sprintf("%q cannot be set up as a server", name), "Run 'dispatch host ls' to list known hosts")
			}
			return a.setupServer(ctx, name)
		},
	}
}

func (a *app) setupServer(ctx context.Context, name string) error {
	retry := fmt.Sprintf("Run 'dispatch server setup %s' again; it continues where it stopped", name)
	target, rexHost := a.hosts.ResolveSSHTarget(ctx, name)
	if hc, known := a.hosts.Find(name); known {
		name = hc.Alias
	} else {
		servers, err := a.client.ListServers(ctx)
		if err != nil {
			return runtimeError(err, "Run 'dispatch daemon status' to check the daemon")
		}
		name = model.HostDisplayName(name, servers)
	}
	if err := a.refuseActiveRuns(name, target); err != nil {
		return err
	}
	a.step("Connecting to " + rexHost)
	machine, err := a.reachMachine(ctx, name, rexHost)
	if err != nil {
		if ctx.Err() != nil {
			return runtimeError(unchangedByInterrupt(name), retry)
		}
		return runtimeError(err, fmt.Sprintf("Check that 'rex -S %s whoami' works", rexHost), retry)
	}
	defer machine.cleanup(ctx)
	report, err := a.installServer(ctx, machine, a.step)
	if err != nil {
		return runtimeError(err, retry)
	}
	hc, err := a.saveServer(context.WithoutCancel(ctx), name, target, rexHost, report.Socket)
	if err != nil {
		return runtimeError(fmt.Errorf("save config: %w", err), retry)
	}
	a.step("Waiting for the link")
	server, err := a.waitForLink(ctx, hc.Alias, report.Version)
	if ctx.Err() != nil {
		return runtimeError(installedButInterrupted(hc.Alias, report.Version), retry)
	}
	if err != nil {
		return runtimeError(err, retry, "Run 'dispatch server ls' to see the state of the link")
	}
	imported, err := a.client.ImportToServer(ctx, hc.Alias)
	if err != nil {
		if ctx.Err() != nil {
			return runtimeError(fmt.Errorf("interrupted; %s is set up, but earlier runs may not have been handed over", hc.Alias), retry)
		}
		return runtimeError(fmt.Errorf("hand over earlier runs: %w", err), retry)
	}
	for _, failed := range imported.Failed {
		report.Warnings = append(report.Warnings, fmt.Sprintf("run %s was not handed over: %s", failed.RunID, failed.Error))
	}
	payload := map[string]any{"server": server, "imported": imported.Imported, "warnings": report.Warnings}
	doc := axi.NewDoc().Object("server", [][2]any{
		{"alias", server.Alias},
		{"link", server.Link},
		{"version", server.Version},
		{"max_runs", server.MaxRuns},
		{"harnesses", strings.Join(report.Harnesses, ", ")},
		{"runs_handed_over", len(imported.Imported)},
	})
	if len(report.Warnings) > 0 {
		doc.List("warnings", report.Warnings)
	}
	doc.Help(
		fmt.Sprintf("Run 'dispatch run start --project <name> --issue <source>:<id> --host %s' to run an agent there", hc.Alias),
		fmt.Sprintf("Run 'dispatch config set scheduler.host_limits.%s 5' to change how many runs it takes", hc.Alias),
	)
	return a.writeOutput(payload, doc)
}

func (a *app) refuseActiveRuns(name, target string) error {
	hc, known := a.hosts.Find(name)
	if !known {
		hc = config.HostConfig{Alias: name, ResourceHost: target}
	}
	runs, err := a.store.ListRuns(store.RunFilter{Owned: true})
	if err != nil {
		return runtimeError(err)
	}
	var active []string
	for _, run := range runs {
		if run.Status.IsActive() && !run.RunsHere() && hosts.Names(hc, run.AssignedHost) {
			active = append(active, run.ID)
		}
	}
	if len(active) == 0 {
		return nil
	}
	return runtimeError(fmt.Errorf("%s still has %d active run(s) started by an older dispatch: %s", name, len(active), strings.Join(active, ", ")),
		"Finish them in their Rex terminals, then run 'dispatch run cancel <run-id>' for each to stop tracking it",
		fmt.Sprintf("Run 'dispatch server setup %s' again afterwards", name),
	)
}

func (a *app) waitForLink(ctx context.Context, alias, version string) (model.HostMetrics, error) {
	ctx, cancel := context.WithTimeout(ctx, linkReadyWait)
	defer cancel()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	var last model.HostMetrics
	for {
		if servers, err := a.client.ListServers(ctx); err == nil {
			for _, server := range servers {
				if server.Alias == alias {
					last = server
				}
			}
		}
		if last.Link == string(link.Ready) && last.Version == version {
			return last, nil
		}
		select {
		case <-ctx.Done():
			reason := last.LinkDetail
			if reason == "" {
				reason = "it is " + last.Link
			}
			return last, fmt.Errorf("%s was set up but the link is not ready: %s", alias, reason)
		case <-ticker.C:
		}
	}
}

func (a *app) newServerLsCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "ls",
		Short:   "List servers with their link, version, slots and queue",
		Example: "dispatch server ls\ndispatch server ls --json",
		Args:    exactArgs(0, "dispatch server ls accepts no arguments", "Run 'dispatch server ls'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if err := a.initMaster(ctx); err != nil {
				return err
			}
			servers, err := a.client.ListServers(ctx)
			if err != nil {
				return runtimeError(err, "Run 'dispatch daemon status' to check the daemon")
			}
			if a.jsonOut {
				return a.writeJSON(servers)
			}
			rows := make([][]string, 0, len(servers))
			for _, s := range servers {
				rows = append(rows, []string{s.Alias, s.Link, s.Version, serverSlots(s), serverQueue(s), s.LinkDetail})
			}
			return a.writeDoc(axi.NewDoc().
				Table("servers", []string{"alias", "link", "version", "slots", "queued", "detail"}, rows).
				Help(serverHints(servers)...))
		},
	}
}

func serverSlots(s model.HostMetrics) string {
	if s.Link == model.LinkNotSetUp || s.Version == "" {
		return ""
	}
	return fmt.Sprintf("%d/%d", s.ActiveRuns, s.MaxRuns)
}

func serverQueue(s model.HostMetrics) string {
	if serverSlots(s) == "" {
		return ""
	}
	return strconv.Itoa(s.QueuedRuns)
}

func serverHints(servers []model.HostMetrics) []string {
	hints := map[string]string{}
	for _, s := range servers {
		switch s.Link {
		case model.LinkNotSetUp:
			hints["setup"] = fmt.Sprintf("Run 'dispatch server setup %s' to let it run agents", s.Alias)
		case string(link.NeedsUpdate):
			hints["update"] = fmt.Sprintf("Run 'dispatch server update %s' to update it", s.Alias)
		case string(link.Ready):
			hints["limit"] = fmt.Sprintf("Run 'dispatch config set scheduler.host_limits.%s 5' to change how many runs it takes", s.Alias)
		}
	}
	var out []string
	for _, key := range []string{"update", "setup", "limit"} {
		if hint := hints[key]; hint != "" {
			out = append(out, hint)
		}
	}
	if len(out) == 0 {
		out = append(out, "Run 'dispatch host register worker1 ssh://worker1.local' to add a host, then 'dispatch server setup worker1'")
	}
	return out
}

func (a *app) newServerUpdateCmd() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:     "update [server]",
		Short:   "Put this machine's dispatch version on a server; its agents keep running",
		Example: "dispatch server update worker1\ndispatch server update --all",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, release := a.interruptible(cmd.Context())
			defer release()
			if all == (len(args) == 1) {
				return usageError("pass either a server name or --all", "Run 'dispatch server update --all'", "Run 'dispatch server ls' to list servers")
			}
			if err := a.initMaster(ctx); err != nil {
				return err
			}
			var targets []config.HostConfig
			for _, hc := range a.cfg.Hosts {
				if hc.Server && (all || strings.EqualFold(hc.Alias, args[0])) {
					targets = append(targets, hc)
				}
			}
			if len(targets) == 0 {
				return runtimeError(errors.New("no such server"), "Run 'dispatch server ls' to list servers")
			}
			return a.updateServers(ctx, targets)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "Update every server")
	return cmd
}

type serverUpdate struct {
	Alias   string `json:"alias"`
	Updated bool   `json:"updated"`
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
}

func (a *app) updateServers(ctx context.Context, targets []config.HostConfig) error {
	results := make([]serverUpdate, 0, len(targets))
	rows := make([][]string, 0, len(targets))
	failed := false
	for _, hc := range targets {
		res := serverUpdate{Alias: hc.Alias}
		version, err := "", errors.New("not updated: interrupted")
		if ctx.Err() == nil {
			version, err = a.updateServer(ctx, hc)
		}
		res.Updated, res.Version = version != "", version
		if err != nil {
			res.Error, failed = err.Error(), true
		}
		results = append(results, res)
		rows = append(rows, []string{res.Alias, strconv.FormatBool(res.Updated), res.Version, res.Error})
	}
	hints := []string{"Run 'dispatch server ls' to see every server"}
	if failed && ctx.Err() != nil {
		hints = append(hints, "Run the update again to finish it; it is safe to repeat")
	}
	doc := axi.NewDoc().Table("updated", []string{"alias", "updated", "version", "error"}, rows).Help(hints...)
	if err := a.writeOutput(results, doc); err != nil {
		return err
	}
	if failed {
		return &ExitError{Code: 1, Silent: true}
	}
	return nil
}

func (a *app) updateServer(ctx context.Context, hc config.HostConfig) (string, error) {
	target, rexHost := a.hosts.ResolveTarget(hc.Alias)
	a.step("Connecting to " + rexHost)
	machine, err := a.reachMachine(ctx, hc.Alias, rexHost)
	if err != nil {
		if ctx.Err() != nil {
			return "", unchangedByInterrupt(hc.Alias)
		}
		return "", err
	}
	defer machine.cleanup(ctx)
	report, err := a.installServer(ctx, machine, a.step)
	if err != nil {
		return "", err
	}
	if _, err := a.saveServer(context.WithoutCancel(ctx), hc.Alias, target, rexHost, report.Socket); err != nil {
		return "", fmt.Errorf("save config: %w", err)
	}
	server, err := a.waitForLink(ctx, hc.Alias, report.Version)
	if ctx.Err() != nil {
		return report.Version, installedButInterrupted(hc.Alias, report.Version)
	}
	if err != nil {
		return "", err
	}
	return server.Version, nil
}

func (a *app) newServerRemoveCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:     "remove <server>",
		Short:   "Stop using a server",
		Example: "dispatch server remove worker1\ndispatch server remove worker1 --force",
		Args:    exactArgs(1, "missing required argument <server>", "Run 'dispatch server ls' to list servers"),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if err := a.initMaster(ctx); err != nil {
				return err
			}
			hc, known := a.hosts.Find(args[0])
			if !known || !hc.Server {
				return runtimeError(fmt.Errorf("%s is not a server", args[0]), "Run 'dispatch server ls' to list servers")
			}
			cancelled, err := a.client.ForgetServer(ctx, hc.Alias, force)
			if err != nil {
				return runtimeError(err,
					"Run 'dispatch run ls' to see its runs, and close or finish them first",
					fmt.Sprintf("Run 'dispatch server remove %s --force' if the machine is gone for good; its runs are cancelled here", hc.Alias),
				)
			}
			a.step("Turning off the service on " + hc.Alias)
			warnings := []string{}
			if err := a.releaseServer(ctx, hc); err != nil {
				warnings = append(warnings, fmt.Sprintf("the service on %s was left as it is: %v", hc.Alias, err))
			}
			payload := map[string]any{"removed": hc.Alias, "cancelled": cancelled, "warnings": warnings}
			doc := axi.NewDoc().KV("removed", hc.Alias)
			if len(cancelled) > 0 {
				doc.List("cancelled", cancelled)
			}
			if len(warnings) > 0 {
				doc.List("warnings", warnings)
			}
			doc.Help(
				"Run 'dispatch server ls' to see the remaining servers",
				fmt.Sprintf("Run 'dispatch server setup %s' to use it again", hc.Alias),
			)
			return a.writeOutput(payload, doc)
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Cancel its unfinished runs on this machine, for a server that is gone for good")
	return cmd
}

func (a *app) releaseServer(ctx context.Context, hc config.HostConfig) error {
	_, rexHost := a.hosts.ResolveTarget(hc.Alias)
	machine, err := a.reachMachine(ctx, hc.Alias, rexHost)
	if err != nil {
		return err
	}
	defer machine.cleanup(ctx)
	master, err := a.cfg.MasterID()
	if err != nil {
		return err
	}
	_, err = machine.exec(ctx, shellWord(path.Join(machine.binDir(), "dispatch"))+" server leave --json --master "+shellWord(master))
	return err
}

func (a *app) setServerLimit(ctx context.Context, name, value string) (ipc.ServerState, bool, error) {
	hc, known := a.hosts.Find(name)
	if !known || !hc.Server {
		return ipc.ServerState{}, false, nil
	}
	var limit *int
	if !strings.EqualFold(value, "default") {
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return ipc.ServerState{}, true, usageError(fmt.Sprintf("invalid run limit %q for %s", value, hc.Alias),
				fmt.Sprintf("Run 'dispatch config set scheduler.host_limits.%s 5' (0 takes no new runs, default resets it to %d)", hc.Alias, config.DefaultMaxRuns))
		}
		limit = &n
	}
	if err := a.ensureDaemon(ctx); err != nil {
		return ipc.ServerState{}, true, runtimeError(err, "Run 'dispatch daemon start' to start the background scheduler")
	}
	state, err := a.client.LimitServer(ctx, hc.Alias, limit)
	if err != nil {
		return state, true, runtimeError(err, "Run 'dispatch server ls' to check the server")
	}
	return state, true, nil
}

func (a *app) refreshRunFiles(ctx context.Context, run model.Run) string {
	if !run.IsMirror() || !a.client.Ping(ctx) {
		return ""
	}
	if err := a.client.SyncRunFiles(ctx, run.ID); err != nil {
		return "showing the copy on this machine: " + err.Error()
	}
	return ""
}
