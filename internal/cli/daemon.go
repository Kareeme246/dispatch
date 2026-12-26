package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/spf13/cobra"
)

func (a *app) newDaemonCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "daemon",
		Short:   "Manage the background scheduler daemon",
		Example: "dispatch daemon start\ndispatch daemon status\ndispatch daemon logs\ndispatch daemon stop",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}

	var foreground bool
	startCmd := &cobra.Command{
		Use:     "start",
		Short:   "Start the background scheduler daemon",
		Example: "dispatch daemon start\ndispatch daemon start --foreground",
		Args:    exactArgs(0, "dispatch daemon start accepts no arguments", "Run 'dispatch daemon start'", "Run 'dispatch daemon start --foreground'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			if foreground {
				sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
				defer stop()
				d := daemon.New(a.cfg, a.store, a.runner)
				if err := d.Start(sigCtx); err != nil {
					return runtimeError(err,
						"Run 'dispatch daemon status' to inspect the running daemon",
						"Run 'dispatch daemon stop' to stop an existing daemon",
					)
				}
				return nil
			}
			if err := a.ensureDaemon(ctx); err != nil {
				return runtimeError(err,
					"Run 'dispatch daemon start --foreground' to inspect startup logs",
					"Run 'dispatch doctor' to check your environment",
				)
			}
			st, err := a.client.Status(ctx)
			if err != nil {
				return runtimeError(err,
					"Run 'dispatch daemon status' to check daemon health",
				)
			}
			doc := daemonStatusDoc(st,
				"Run 'dispatch daemon status' to inspect scheduler status",
				"Run 'dispatch daemon stop' to stop the daemon",
			)
			return a.writeOutput(st, doc)
		},
	}
	startCmd.Flags().BoolVar(&foreground, "foreground", false, "Run daemon in the foreground")

	stopCmd := &cobra.Command{
		Use:     "stop",
		Short:   "Stop the running scheduler daemon",
		Example: "dispatch daemon stop",
		Args:    exactArgs(0, "dispatch daemon stop accepts no arguments", "Run 'dispatch daemon stop'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			statusCtx, statusCancel := context.WithTimeout(ctx, time.Second)
			st, statusErr := a.client.Status(statusCtx)
			statusCancel()
			if statusErr != nil || !st.Running {
				if daemon.IsLockHeld(a.cfg) {
					if err := daemon.WaitUntilStopped(ctx, a.cfg, 0, daemon.DefaultStopWait); err != nil {
						return runtimeError(fmt.Errorf("wait for daemon shutdown: %w", err),
							"Run 'dispatch daemon status' to check daemon state",
						)
					}
					payload := map[string]any{
						"stopped":     true,
						"was_running": true,
						"socket_path": a.cfg.SocketPath(),
					}
					doc := axi.NewDoc().
						KV("stopped", true).
						KV("was_running", true).
						KV("socket_path", axi.CollapseHome(a.cfg.SocketPath())).
						Help("Run 'dispatch daemon start' to restart the daemon")
					return a.writeOutput(payload, doc)
				}
				payload := map[string]any{
					"stopped":     true,
					"was_running": false,
					"socket_path": a.cfg.SocketPath(),
				}
				doc := axi.NewDoc().
					KV("stopped", true).
					KV("was_running", false).
					KV("socket_path", axi.CollapseHome(a.cfg.SocketPath())).
					Help("Run 'dispatch daemon start' to start the daemon")
				return a.writeOutput(payload, doc)
			}
			if err := a.client.Stop(ctx); err != nil {
				return runtimeError(fmt.Errorf("stop daemon: %w", err),
					"Run 'dispatch daemon status' to check daemon state",
				)
			}
			if err := daemon.WaitUntilStopped(ctx, a.cfg, st.PID, daemon.DefaultStopWait); err != nil {
				return runtimeError(fmt.Errorf("wait for daemon shutdown: %w", err),
					"Run 'dispatch daemon status' to check daemon state",
				)
			}
			payload := map[string]any{
				"stopped":     true,
				"was_running": true,
				"socket_path": a.cfg.SocketPath(),
			}
			doc := axi.NewDoc().
				KV("stopped", true).
				KV("was_running", true).
				KV("socket_path", axi.CollapseHome(a.cfg.SocketPath())).
				Help("Run 'dispatch daemon start' to restart the daemon")
			return a.writeOutput(payload, doc)
		},
	}

	statusCmd := &cobra.Command{
		Use:     "status",
		Short:   "Show scheduler daemon status",
		Example: "dispatch daemon status\ndispatch daemon status --json",
		Args:    exactArgs(0, "dispatch daemon status accepts no arguments", "Run 'dispatch daemon status'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			st, err := a.client.Status(ctx)
			if err != nil {
				activeCount := 0
				queuedCount := 0
				if active, aerr := a.store.ListActiveRuns(); aerr == nil {
					activeCount = len(active)
				}
				if queued, qerr := a.store.ListQueuedRuns(); qerr == nil {
					queuedCount = len(queued)
				}
				st = model.DaemonStatus{
					Running:    false,
					SocketPath: a.cfg.SocketPath(),
					ActiveRuns: activeCount,
					QueuedRuns: queuedCount,
				}
			}
			var hints []string
			if st.Running {
				hints = []string{
					"Run 'dispatch run ls' to view active and queued runs",
					"Run 'dispatch daemon stop' to stop the daemon",
				}
			} else {
				hints = []string{
					"Run 'dispatch daemon start' to start the background scheduler",
					"Run 'dispatch daemon start --foreground' to run in the foreground",
				}
			}
			doc := daemonStatusDoc(st, hints...)
			return a.writeOutput(st, doc)
		},
	}

	var (
		logsLines int
		logsFull  bool
	)
	logsCmd := &cobra.Command{
		Use:     "logs",
		Short:   "Show structured debug telemetry logs for the daemon",
		Example: "dispatch daemon logs\ndispatch daemon logs --lines 100 --full\ndispatch daemon logs --json",
		Args:    exactArgs(0, "dispatch daemon logs accepts no positional arguments", "Run 'dispatch daemon logs'", "Run 'dispatch daemon logs --lines 100'"),
		RunE: func(_ *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			if logsLines < 0 {
				return usageError(
					fmt.Sprintf("invalid --lines %d (must be >= 0)", logsLines),
					"Run 'dispatch daemon logs --lines 50'",
				)
			}
			logPath := debuglog.DaemonLogPath(a.cfg.BaseDir)
			entries, err := debuglog.ReadFile(logPath, logsLines)
			if err != nil {
				return runtimeError(fmt.Errorf("read daemon log: %w", err),
					"Run 'dispatch daemon status' to inspect scheduler daemon health",
				)
			}
			if a.jsonOut {
				return a.writeJSON(map[string]any{
					"log_path": logPath,
					"entries":  entries,
				})
			}

			cols, rows := buildLogTable(entries, true, logsFull)
			hints := make([]string, 0, 3)
			if !logsFull {
				hints = append(hints, "Run 'dispatch daemon logs --full' to include commands, stdout, stderr, and details")
			}
			hints = append(hints,
				"Run 'dispatch daemon status' to inspect scheduler daemon health",
				"Run 'dispatch run ls' to list runs and inspect per-run logs",
			)
			doc := axi.NewDoc().
				KV("log_path", axi.CollapseHome(logPath)).
				Table("logs", cols, rows).
				Help(hints...)
			return a.writeDoc(doc)
		},
	}
	logsCmd.Flags().IntVar(&logsLines, "lines", 50, "Number of most recent log entries to show (0 for all)")
	logsCmd.Flags().BoolVar(&logsFull, "full", false, "Include full command, stdout, stderr, and details columns")

	cmd.AddCommand(startCmd, stopCmd, statusCmd, logsCmd)
	return cmd
}

func formatLogDuration(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return strconv.FormatInt(ms, 10)
}

func formatLogDetails(details map[string]any) string {
	if len(details) == 0 {
		return ""
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return ""
	}
	return string(raw)
}

func buildLogTable(entries []debuglog.Entry, includeRunID bool, full bool) ([]string, [][]string) {
	cols := []string{"time", "level", "component", "action"}
	if includeRunID {
		cols = append(cols, "run_id")
	}
	cols = append(cols, "host", "duration_ms", "error")
	if full {
		cols = append(cols, "command", "stdout", "stderr", "details")
	}

	rows := make([][]string, 0, len(entries))
	for _, e := range entries {
		row := []string{
			shortTime(e.Timestamp),
			e.Level,
			e.Component,
			e.Action,
		}
		if includeRunID {
			row = append(row, e.RunID)
		}
		row = append(row, e.Host, formatLogDuration(e.DurationMS), e.Error)
		if full {
			row = append(row, e.Command, e.Stdout, e.Stderr, formatLogDetails(e.Details))
		}
		rows = append(rows, row)
	}
	return cols, rows
}

func daemonStatusDoc(st model.DaemonStatus, hints ...string) *axi.Doc {
	fields := [][2]any{
		{"running", st.Running},
		{"pid", st.PID},
		{"socket_path", axi.CollapseHome(st.SocketPath)},
		{"active_runs", st.ActiveRuns},
		{"queued_runs", st.QueuedRuns},
	}
	if !st.StartedAt.IsZero() {
		fields = append(fields, [2]any{"started_at", shortTime(st.StartedAt)})
	}
	if !st.LastPollAt.IsZero() {
		fields = append(fields, [2]any{"last_poll_at", shortTime(st.LastPollAt)})
	}
	if st.ResourceErr != "" {
		fields = append(fields, [2]any{"resource_err", st.ResourceErr})
	}
	return axi.NewDoc().Object("daemon", fields).Help(hints...)
}
