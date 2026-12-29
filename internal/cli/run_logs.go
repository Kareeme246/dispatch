package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/spf13/cobra"
)

func (a *app) newRunLogsCmd() *cobra.Command {
	var (
		logsLines int
		logsFull  bool
	)
	logsCmd := &cobra.Command{
		Use:     "logs <run-id>",
		Short:   "Show structured debug telemetry logs for a run",
		Example: "dispatch run logs 20261211-120000-github42-ab12\ndispatch run logs <run-id> --lines 100 --full\ndispatch run logs <run-id> --json",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch run ls' to list runs and find a run ID",
			"Run 'dispatch run logs <run-id>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			if logsLines < 0 {
				return usageError(
					fmt.Sprintf("invalid --lines %d (must be >= 0)", logsLines),
					fmt.Sprintf("Run 'dispatch run logs %s --lines 50'", strings.TrimSpace(args[0])),
				)
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			run, err := a.loadRun(ctx, args[0])
			if err != nil {
				return err
			}
			copyNote := a.refreshRunFiles(ctx, run)
			logPath := debuglog.RunLogPath(run.RunDir)
			entries, err := debuglog.ReadFile(logPath, logsLines)
			if err != nil {
				return runtimeError(fmt.Errorf("read run debug log: %w", err),
					fmt.Sprintf("Run 'dispatch run inspect %s' to check run metadata", run.ID),
					"Run 'dispatch daemon logs' to inspect global daemon logs",
				)
			}
			if a.jsonOut {
				return a.writeJSON(map[string]any{
					"run_id":   run.ID,
					"log_path": logPath,
					"entries":  entries,
				})
			}

			cols, rows := buildLogTable(entries, false, logsFull)
			hints := make([]string, 0, 3)
			if !logsFull {
				hints = append(hints, fmt.Sprintf("Run 'dispatch run logs %s --full' to include commands, stdout, stderr, and details", run.ID))
			}
			hints = append(hints,
				fmt.Sprintf("Run 'dispatch run inspect %s' to inspect run metadata, events, and artifacts", run.ID),
				"Run 'dispatch daemon logs' to inspect global daemon telemetry",
			)
			doc := axi.NewDoc().
				KV("run_id", run.ID).
				KV("log_path", axi.CollapseHome(logPath))
			if copyNote != "" {
				doc.KV("note", copyNote)
			}
			doc.Table("logs", cols, rows).Help(hints...)
			return a.writeDoc(doc)
		},
	}
	logsCmd.Flags().IntVar(&logsLines, "lines", 50, "Number of most recent log entries to show (0 for all)")
	logsCmd.Flags().BoolVar(&logsFull, "full", false, "Include full command, stdout, stderr, and details columns")
	return logsCmd
}
