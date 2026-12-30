package cli

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/spf13/cobra"
)

func statusNames() string {
	names := make([]string, len(model.AllRunStatuses))
	for i, s := range model.AllRunStatuses {
		names[i] = string(s)
	}
	return strings.Join(names, ", ")
}

func (a *app) newRunLsCmd() *cobra.Command {
	var (
		lsProject string
		lsStatus  string
		lsFields  string
		lsHistory bool
		lsAll     bool
	)
	lsCmd := &cobra.Command{
		Use:     "ls",
		Short:   "List live agent runs (queued, running, waiting, parked or awaiting merge); --history for finished ones",
		Example: "dispatch run ls\ndispatch run ls --history\ndispatch run ls --all --project app\ndispatch run ls --status parked --fields id,project,issue,status,msg",
		Args:    exactArgs(0, "dispatch run ls accepts no positional arguments", "Run 'dispatch run ls'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			status := model.RunStatus(strings.ToLower(strings.TrimSpace(lsStatus)))
			if status != "" && !model.ValidRunStatus(status) {
				return usageError(
					fmt.Sprintf("invalid --status %q (valid: %s)", lsStatus, statusNames()),
					"Run 'dispatch run ls --status working'",
					"Run 'dispatch run ls --all' to list every run",
				)
			}
			if lsHistory && lsAll {
				return usageError("--history and --all cannot be combined", "Run 'dispatch run ls --history'")
			}

			runs, err := a.listRuns(ctx, lsProject, status)
			if err != nil {
				return err
			}
			runs = selectRunScope(runs, status, lsHistory, lsAll)
			if a.jsonOut {
				return a.writeJSON(runs)
			}

			allCols := []string{"id", "project", "issue", "task", "harness", "model", "host", "priority", "status", "msg", "pr", "created", "finished"}
			allRows := make([][]string, 0, len(runs))
			for _, r := range runs {
				host := r.AssignedHost
				if host == "" {
					host = r.RequestedHost
				}
				allRows = append(allRows, []string{
					r.ID,
					r.Project,
					runIssueColumn(r),
					string(r.Task),
					r.Harness,
					r.Model,
					model.HostDisplayName(host, nil),
					string(r.Priority),
					string(r.Status),
					r.StatusMsg,
					prLabel(r),
					shortTime(r.CreatedAt),
					optTimeStr(r.FinishedAt),
				})
			}
			defaultCols := "id,project,issue,host,status,msg,pr,created"
			if lsHistory {
				defaultCols = "id,project,issue,host,status,msg,pr,finished"
			}
			fields := lsFields
			if strings.TrimSpace(fields) == "" {
				fields = defaultCols
			}
			cols, rows, err := axi.FilterColumns(allCols, allRows, fields)
			if err != nil {
				return usageError(err.Error(),
					"Run 'dispatch run ls --fields id,project,issue,status,msg'",
					"Run 'dispatch run ls' to show the default fields",
				)
			}

			hints := make([]string, 0, 3)
			switch {
			case len(runs) > 0:
				hints = append(hints, runNextSteps(runs[0])...)
			case lsHistory:
				hints = append(hints, "Run 'dispatch run ls' to list live runs")
			default:
				hints = append(hints,
					"Run 'dispatch run start --project <name> --issue <source>:<id> --host <alias|auto>' to start a run",
					"Run 'dispatch run ls --history' to list finished, failed and cancelled runs",
				)
			}
			doc := axi.NewDoc().Table("runs", cols, rows).Help(hints...)
			return a.writeDoc(doc)
		},
	}
	lsCmd.Flags().StringVar(&lsProject, "project", "", "Filter by project name")
	lsCmd.Flags().StringVar(&lsStatus, "status", "", "Filter by status ("+strings.ReplaceAll(statusNames(), ", ", "|")+")")
	lsCmd.Flags().StringVar(&lsFields, "fields", "", "Comma-separated columns (id,project,issue,task,harness,model,host,priority,status,msg,pr,created,finished)")
	lsCmd.Flags().BoolVar(&lsHistory, "history", false, "List finished, failed and cancelled runs, newest first")
	lsCmd.Flags().BoolVar(&lsAll, "all", false, "List every run, live and historical")
	return lsCmd
}

func (a *app) listRuns(ctx context.Context, project string, status model.RunStatus) ([]model.Run, error) {
	project = strings.TrimSpace(project)
	list := func() ([]model.Run, error) {
		if a.client.Ping(ctx) {
			return a.client.ListRuns(ctx, project, status)
		}
		return a.store.ListRuns(store.RunFilter{Project: project, Status: status})
	}
	runs, err := list()
	if err != nil {
		return nil, runtimeError(fmt.Errorf("list runs: %w", err),
			"Run 'dispatch daemon status' to inspect daemon health",
		)
	}
	return runs, nil
}

func selectRunScope(runs []model.Run, status model.RunStatus, history, all bool) []model.Run {
	if status != "" || all {
		return runs
	}
	out := make([]model.Run, 0, len(runs))
	for _, r := range runs {
		if r.Status.IsTerminal() == history {
			out = append(out, r)
		}
	}
	if history {
		sort.SliceStable(out, func(i, j int) bool { return runEndTime(out[i]).After(runEndTime(out[j])) })
	}
	return out
}

func runEndTime(r model.Run) time.Time {
	if r.FinishedAt != nil {
		return *r.FinishedAt
	}
	return r.UpdatedAt
}

func prLabel(r model.Run) string {
	if r.PRNumber == 0 {
		return ""
	}
	if r.PRState == "" {
		return fmt.Sprintf("#%d", r.PRNumber)
	}
	return fmt.Sprintf("#%d %s", r.PRNumber, r.PRState)
}

func runNextSteps(r model.Run) []string {
	switch r.Status {
	case model.RunParked:
		return []string{
			fmt.Sprintf("Run 'dispatch run resume %s' to restart the agent in its preserved %s", r.ID, r.WorkspaceKind()),
			fmt.Sprintf("Run 'dispatch run close %s' to close the run and clean up its %s", r.ID, r.WorkspaceKind()),
		}
	case model.RunAwaitingMerge:
		return awaitingMergeSteps(r)
	case model.RunBlocked, model.RunIdle:
		return append([]string{
			fmt.Sprintf("Run 'dispatch run focus %s' to jump to the agent's terminal", r.ID),
			fmt.Sprintf("Run 'dispatch run close %s' to close and clean up the run", r.ID),
		}, releaseHints(r)...)
	case model.RunDisconnected:
		return []string{
			fmt.Sprintf("Run 'dispatch run inspect %s' to inspect disconnect duration and host status", r.ID),
			"Run 'dispatch server ls' to check the link to its server; the run carries on there",
		}
	case model.RunWorking:
		return []string{
			fmt.Sprintf("Run 'dispatch run wait %s' to block until it needs attention or ends", r.ID),
			fmt.Sprintf("Run 'dispatch run suspend %s' to pause it and keep its %s", r.ID, r.WorkspaceKind()),
		}
	case model.RunQueued:
		return []string{
			fmt.Sprintf("Run 'dispatch run wait %s' to block until it needs attention or ends", r.ID),
			fmt.Sprintf("Run 'dispatch run close %s' to cancel it before its agent starts", r.ID),
		}
	case model.RunProvisioning:
		return []string{
			fmt.Sprintf("Run 'dispatch run wait %s' to block until it needs attention or ends", r.ID),
			fmt.Sprintf("Run 'dispatch run close %s --force' to cancel provisioning", r.ID),
		}
	}
	hints := []string{fmt.Sprintf("Run 'dispatch run inspect %s' to view run details and events", r.ID)}
	if r.HasWorkspace() {
		hints = append(hints, fmt.Sprintf("Run 'dispatch run close %s' to return its kept %s", r.ID, r.WorkspaceKind()))
	}
	return hints
}

func waitCondition(until string) (func(model.Run) bool, error) {
	switch strings.ToLower(strings.TrimSpace(until)) {
	case "", "attention":
		return model.Run.NeedsAttention, nil
	case "done":
		return func(r model.Run) bool { return r.Status.IsTerminal() }, nil
	default:
		return nil, usageError(fmt.Sprintf("invalid --until %q (valid: attention, done)", until),
			"Run 'dispatch run wait <run-id> --until done'")
	}
}

func (a *app) newRunWaitCmd() *cobra.Command {
	var (
		until    string
		timeout  time.Duration
		interval time.Duration
	)
	waitCmd := &cobra.Command{
		Use:   "wait <run-id>",
		Short: "Block until a run needs attention (waiting, parked, awaiting merge or ended) or, with --until done, until it ends",
		Example: "dispatch run wait <run-id>\n" +
			"dispatch run wait <run-id> --until done --timeout 2h",
		Args: exactArgs(1, "dispatch run wait requires a run ID", "Run 'dispatch run ls' to find run IDs"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			done, werr := waitCondition(until)
			if werr != nil {
				return werr
			}
			if interval <= 0 {
				interval = 3 * time.Second
			}
			deadline := time.Now().Add(timeout)
			for {
				run, err := a.loadRun(ctx, args[0])
				if err != nil {
					return err
				}
				if done(run) {
					if a.jsonOut {
						return a.writeJSON(run)
					}
					return a.writeDoc(runDetailDoc(run, runNextSteps(run)...))
				}
				if timeout > 0 && time.Now().After(deadline) {
					return runtimeError(fmt.Errorf("run %s is still %s after %s", run.ID, run.Status, timeout),
						fmt.Sprintf("Run 'dispatch run wait %s' again to keep waiting", run.ID),
						fmt.Sprintf("Run 'dispatch run inspect %s' to view its progress", run.ID),
					)
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(interval):
				}
			}
		},
	}
	waitCmd.Flags().StringVar(&until, "until", "attention", "Stop condition: attention (blocked, idle, parked, awaiting merge or ended) or done (finished, failed or cancelled)")
	waitCmd.Flags().DurationVar(&timeout, "timeout", 0, "Give up after this long, e.g. 30m (default: wait forever)")
	waitCmd.Flags().DurationVar(&interval, "interval", 3*time.Second, "How often to check the run")
	return waitCmd
}
