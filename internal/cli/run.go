package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/spf13/cobra"
)

func (a *app) newRunCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "run",
		Short:   "Dispatch, inspect, focus, resume, cancel, and clean up agent runs",
		Example: "dispatch run start --project app --issue 42 --harness claude\ndispatch run ls\ndispatch run inspect <run-id>\ndispatch run logs <run-id> --full\ndispatch run resume <run-id>",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}

	var (
		startProject        string
		startIssue          string
		startSource         string
		startTitle          string
		startTask           string
		startDesignHook     string
		startHarness        string
		startModel          string
		startEffort         string
		startSubagents      string
		startSubagentsNote  string
		startHost           string
		startPriority       string
		startDelivery       string
		startIdempotencyKey string
		startForce          bool
		startNoDaemon       bool
	)
	startCmd := &cobra.Command{
		Use:   "start",
		Short: "Queue and dispatch a coding agent run for an issue",
		Example: strings.Join([]string{
			"dispatch run start --project app --issue 42 --task design --design-hook native-plan --harness claude",
			"dispatch run start --project app --issue 42 --task implement --delivery adversarial --subagents 2-5 --harness claude",
		}, "\n"),
		Args: exactArgs(0, "dispatch run start accepts flags only, no positional arguments",
			"Run 'dispatch run start --project <name> --issue <id> --harness claude'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}

			projectName := strings.TrimSpace(startProject)
			if projectName == "" {
				return usageError("missing required flag --project",
					"Run 'dispatch project ls' to list registered projects",
					"Run 'dispatch run start --project <name> --issue <id> --harness claude'",
				)
			}
			issueID := strings.TrimSpace(startIssue)
			if issueID == "" {
				return usageError("missing required flag --issue",
					fmt.Sprintf("Run 'dispatch issue ls --project %s' to browse open issues", projectName),
					fmt.Sprintf("Run 'dispatch run start --project %s --issue <id> --harness claude'", projectName),
				)
			}

			if _, err := a.store.GetProject(projectName); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return runtimeError(fmt.Errorf("project %q not found", projectName),
						"Run 'dispatch project ls' to view registered projects",
						"Run 'dispatch project add /path/to/repo' to register a project",
					)
				}
				return runtimeError(err, "Run 'dispatch project ls' to view registered projects")
			}

			source := strings.ToLower(strings.TrimSpace(startSource))
			if source == "" {
				source = "github"
			}
			if _, ok := a.issues.Get(source); !ok {
				return usageError(
					fmt.Sprintf("invalid --source %q (valid: %s)", startSource, strings.Join(a.issues.Names(), ", ")),
					fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --source github --harness claude'", projectName, issueID),
				)
			}

			task := model.TaskType(strings.ToLower(strings.TrimSpace(startTask)))
			if task == "" {
				task = model.TaskImplement
			}
			if !model.ValidTaskType(task) {
				return usageError(
					fmt.Sprintf("invalid --task %q (valid: design, implement, design+implement)", startTask),
					fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --task design --harness claude'", projectName, issueID),
					fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --task implement --harness claude'", projectName, issueID),
				)
			}

			priority := model.Priority(strings.ToLower(strings.TrimSpace(startPriority)))
			if priority == "" {
				priority = model.PriorityNormal
			}
			if !model.ValidPriority(priority) {
				return usageError(
					fmt.Sprintf("invalid --priority %q (valid: critical, high, normal, low)", startPriority),
					fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --priority high --harness claude'", projectName, issueID),
				)
			}

			subagents := model.SubagentTier(strings.TrimSpace(startSubagents))
			if subagents == "" {
				subagents = model.SubagentsNone
			}
			if !model.ValidSubagentTier(subagents) {
				return usageError(
					fmt.Sprintf("invalid --subagents %q (valid: 0, 2-5, 5-10, 10+)", startSubagents),
					fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --subagents 2-5 --harness claude'", projectName, issueID),
				)
			}

			harnessName := strings.TrimSpace(startHarness)
			if harnessName == "" {
				harnessName = a.defaultHarnessName(ctx)
			}
			hc, ok := a.harnesses.Get(harnessName)
			if !ok || hc.Disabled {
				validHarnesses := a.enabledHarnessNames(ctx)
				return usageError(
					fmt.Sprintf("invalid --harness %q (valid: %s)", harnessName, strings.Join(validHarnesses, ", ")),
					"Run 'dispatch harness ls' to inspect available harnesses",
					fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --harness %s'", projectName, issueID, a.defaultHarnessName(ctx)),
				)
			}

			effort := strings.TrimSpace(startEffort)
			if effort != "" && len(hc.Efforts) > 0 && !containsString(hc.Efforts, effort) {
				return usageError(
					fmt.Sprintf("invalid --effort %q for harness %q (valid: %s)", effort, harnessName, strings.Join(hc.Efforts, ", ")),
					fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --harness %s --effort %s'", projectName, issueID, harnessName, hc.Efforts[0]),
				)
			}

			designHook := strings.TrimSpace(startDesignHook)
			if designHook != "" {
				if _, ok := a.cfg.FindDesignHook(designHook); !ok {
					validHooks := a.designHookNames()
					return usageError(
						fmt.Sprintf("invalid --design-hook %q (valid: %s)", designHook, strings.Join(validHooks, ", ")),
						fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --task design --design-hook %s --harness %s'", projectName, issueID, a.cfg.Hooks.DefaultDesign, harnessName),
					)
				}
			}

			delivery := strings.TrimSpace(startDelivery)
			if delivery != "" {
				_, okDelivery := a.cfg.FindDeliveryHook(delivery)
				_, okDesign := a.cfg.FindDesignHook(delivery)
				if !okDelivery && (task != model.TaskDesign || !okDesign) {
					validHooks := a.deliveryHookNames()
					return usageError(
						fmt.Sprintf("invalid --delivery %q (valid: %s)", delivery, strings.Join(validHooks, ", ")),
						fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --delivery %s --harness %s'", projectName, issueID, a.cfg.Hooks.DefaultDelivery, harnessName),
					)
				}
			}

			host := strings.TrimSpace(startHost)
			if host == "" {
				host = "auto"
			}

			req := model.DispatchRequest{
				Project:        projectName,
				Source:         source,
				IssueID:        issueID,
				IssueTitle:     strings.TrimSpace(startTitle),
				Task:           task,
				DesignHook:     designHook,
				Harness:        harnessName,
				Model:          strings.TrimSpace(startModel),
				Effort:         effort,
				Subagents:      subagents,
				SubagentsNote:  strings.TrimSpace(startSubagentsNote),
				TargetHost:     host,
				Priority:       priority,
				DeliveryMethod: delivery,
				IdempotencyKey: strings.TrimSpace(startIdempotencyKey),
				Force:          startForce,
			}

			var run model.Run
			var err error
			if startNoDaemon {
				d := daemon.New(a.cfg, a.store, a.runner)
				run, err = d.DispatchRun(ctx, req)
				if err != nil {
					return runtimeError(err,
						"Run 'dispatch project ls' to check registered projects",
						"Run 'dispatch run ls' to inspect existing runs",
					)
				}
			} else {
				if err := a.ensureDaemon(ctx); err != nil {
					return runtimeError(err,
						"Run 'dispatch daemon start' to start the background scheduler",
						fmt.Sprintf("Run 'dispatch run start --project %s --issue %s --harness %s --no-daemon' to queue directly in SQLite", projectName, issueID, harnessName),
					)
				}
				run, err = a.client.StartRun(ctx, req)
				if err != nil {
					return runtimeError(err,
						"Run 'dispatch daemon status' to inspect the scheduler daemon",
						"Run 'dispatch run ls' to inspect existing runs",
					)
				}
			}

			doc := runDetailDoc(run,
				fmt.Sprintf("Run 'dispatch run inspect %s' to view transitions and artifacts", run.ID),
				fmt.Sprintf("Run 'dispatch run focus %s' to focus the agent terminal", run.ID),
				fmt.Sprintf("Run 'dispatch run cancel %s' to cancel this run", run.ID),
			)
			return a.writeOutput(run, doc)
		},
	}
	startCmd.Flags().StringVar(&startProject, "project", "", "Registered project name (required)")
	startCmd.Flags().StringVar(&startIssue, "issue", "", "Issue ID or number (required)")
	startCmd.Flags().StringVar(&startSource, "source", "github", "Issue source (github, default=github)")
	startCmd.Flags().StringVar(&startTitle, "title", "", "Optional override for issue title")
	startCmd.Flags().StringVar(&startTask, "task", string(model.TaskImplement), "Task type (design|implement|design+implement, default=implement)")
	startCmd.Flags().StringVar(&startDesignHook, "design-hook", "", "Design workflow hook (lavish-axi|native-plan)")
	startCmd.Flags().StringVar(&startHarness, "harness", "", "Agent harness or profile name (e.g. claude, claude-work, codex, default=claude)")
	startCmd.Flags().StringVar(&startModel, "model", "", "Optional model override for the selected harness (omit to use harness default)")
	startCmd.Flags().StringVar(&startEffort, "effort", "", "Reasoning effort level for the selected harness")
	startCmd.Flags().StringVar(&startSubagents, "subagents", string(model.SubagentsNone), "Sub-agent tier (0|2-5|5-10|10+, default=0)")
	startCmd.Flags().StringVar(&startSubagentsNote, "subagents-note", "", "Special workflow guidance for sub-agents")
	startCmd.Flags().StringVar(&startHost, "host", "auto", "Target host alias or auto (default=auto)")
	startCmd.Flags().StringVar(&startPriority, "priority", string(model.PriorityNormal), "Queue priority (critical|high|normal|low, default=normal)")
	startCmd.Flags().StringVar(&startDelivery, "delivery", "", "Delivery hook (adversarial|human-review|direct-pr)")
	startCmd.Flags().StringVar(&startIdempotencyKey, "idempotency-key", "", "Client-supplied idempotency key for safe retries")
	startCmd.Flags().BoolVar(&startForce, "force", false, "Force creating a new run even if a non-terminal run already exists for the same issue and task")
	startCmd.Flags().BoolVar(&startNoDaemon, "no-daemon", false, "Queue directly in SQLite without contacting or starting the daemon")

	var (
		lsProject string
		lsStatus  string
		lsFields  string
	)
	lsCmd := &cobra.Command{
		Use:     "ls",
		Short:   "List agent runs",
		Example: "dispatch run ls\ndispatch run ls --project app --status working\ndispatch run ls --fields id,project,issue,status",
		Args:    exactArgs(0, "dispatch run ls accepts no positional arguments", "Run 'dispatch run ls'"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			status := model.RunStatus(strings.ToLower(strings.TrimSpace(lsStatus)))
			if status != "" && !validRunStatus(status) {
				return usageError(
					fmt.Sprintf("invalid --status %q (valid: queued, provisioning, working, blocked, idle, finished, failed, cancelled)", lsStatus),
					"Run 'dispatch run ls --status working'",
					"Run 'dispatch run ls' to list all runs",
				)
			}

			var runs []model.Run
			var err error
			if a.client.Ping(ctx) {
				runs, err = a.client.ListRuns(ctx, strings.TrimSpace(lsProject), status)
			} else {
				runs, err = a.store.ListRuns(store.RunFilter{
					Project: strings.TrimSpace(lsProject),
					Status:  status,
				})
			}
			if err != nil {
				return runtimeError(fmt.Errorf("list runs: %w", err),
					"Run 'dispatch daemon status' to inspect daemon health",
				)
			}
			if a.jsonOut {
				return a.writeJSON(runs)
			}

			allCols := []string{"id", "project", "issue", "task", "harness", "model", "host", "priority", "status", "msg", "created"}
			allRows := make([][]string, 0, len(runs))
			for _, r := range runs {
				host := r.AssignedHost
				if host == "" {
					host = r.RequestedHost
				}
				host = model.HostDisplayName(host, nil)
				allRows = append(allRows, []string{
					r.ID,
					r.Project,
					r.IssueID,
					string(r.Task),
					r.Harness,
					r.Model,
					host,
					string(r.Priority),
					string(r.Status),
					r.StatusMsg,
					shortTime(r.CreatedAt),
				})
			}
			cols, rows, err := axi.FilterColumns(allCols, allRows, lsFields)
			if err != nil {
				return usageError(err.Error(),
					"Run 'dispatch run ls --fields id,project,issue,status,msg'",
					"Run 'dispatch run ls' to show all fields",
				)
			}

			hints := make([]string, 0, 2)
			if len(runs) > 0 {
				hints = append(hints,
					fmt.Sprintf("Run 'dispatch run inspect %s' to view run details and events", runs[0].ID),
					fmt.Sprintf("Run 'dispatch run focus %s' to jump to the rex terminal", runs[0].ID),
				)
			} else {
				hints = append(hints,
					"Run 'dispatch run start --project <name> --issue <id> --harness claude' to start a run",
					"Run 'dispatch project ls' to view registered projects",
				)
			}
			doc := axi.NewDoc().Table("runs", cols, rows).Help(hints...)
			return a.writeDoc(doc)
		},
	}
	lsCmd.Flags().StringVar(&lsProject, "project", "", "Filter by project name")
	lsCmd.Flags().StringVar(&lsStatus, "status", "", "Filter by status (queued|provisioning|working|blocked|idle|finished|failed|cancelled)")
	lsCmd.Flags().StringVar(&lsFields, "fields", "", "Comma-separated columns (id,project,issue,task,harness,model,host,priority,status,msg,created)")

	inspectCmd := &cobra.Command{
		Use:     "inspect <run-id>",
		Short:   "Inspect run metadata, event transitions, and artifacts",
		Example: "dispatch run inspect 20261211-120000-github42-ab12\ndispatch run inspect <run-id> --json",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch run ls' to list runs and find a run ID",
			"Run 'dispatch run inspect <run-id>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			run, err := a.loadRun(ctx, args[0])
			if err != nil {
				return err
			}
			events, _ := a.store.ReadEvents(run.RunDir)
			if len(events) > 25 {
				events = events[len(events)-25:]
			}
			_, _ = a.store.SyncRunArtifacts(run)
			artifacts, _ := a.store.ListArtifacts("", run.ID)

			if a.jsonOut {
				return a.writeJSON(map[string]any{
					"run":       run,
					"events":    events,
					"artifacts": artifacts,
					"debug_log": debuglog.RunLogPath(run.RunDir),
				})
			}

			doc := runDetailDoc(run)
			evRows := make([][]string, 0, len(events))
			for _, ev := range events {
				evRows = append(evRows, []string{
					shortTime(ev.Timestamp),
					ev.Type,
					string(ev.Status),
					ev.Source,
					ev.Message,
				})
			}
			doc.Table("events", []string{"timestamp", "type", "status", "source", "message"}, evRows)

			artRows := make([][]string, 0, len(artifacts))
			for _, art := range artifacts {
				artRows = append(artRows, []string{
					art.ID,
					art.Kind,
					art.Title,
					axi.CollapseHome(art.Path),
				})
			}
			doc.Table("artifacts", []string{"id", "kind", "title", "path"}, artRows)

			hints := make([]string, 0, 6)
			logsHint := fmt.Sprintf("Run 'dispatch run logs %s --full' to inspect launch telemetry and debug logs", run.ID)
			if run.Status == model.RunFailed {
				hints = append(hints, logsHint)
			}
			if run.RexSessionID != "" {
				hints = append(hints, fmt.Sprintf("Run 'dispatch run focus %s' to focus the agent session", run.ID))
			}
			if run.RexHost != "" {
				hints = append(hints, fmt.Sprintf("Run 'dispatch run proxy %s' to forward and open a remote board or dev server", run.ID))
			}
			if run.Status == model.RunFailed && run.WorktreePath != "" {
				hints = append(hints, fmt.Sprintf("Run 'dispatch run resume %s' to resume in the preserved worktree", run.ID))
			}
			if !run.Status.IsTerminal() {
				hints = append(hints, fmt.Sprintf("Run 'dispatch run cancel %s' to cancel this run", run.ID))
			}
			if run.WorktreePath != "" {
				hints = append(hints, fmt.Sprintf("Run 'dispatch run cleanup %s' to return the leased worktree", run.ID))
			}
			if len(artifacts) > 0 {
				hints = append(hints, fmt.Sprintf("Run 'dispatch artifact open %s' to open the run artifact", run.ID))
			}
			if run.Status != model.RunFailed {
				hints = append(hints, logsHint)
			}
			doc.Help(hints...)
			return a.writeDoc(doc)
		},
	}

	focusCmd := &cobra.Command{
		Use:     "focus <run-id>",
		Short:   "Focus the rex terminal window for a run",
		Example: "dispatch run focus 20261211-120000-github42-ab12",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch run ls' to list active runs",
			"Run 'dispatch run focus <run-id>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			id := strings.TrimSpace(args[0])
			viewerBlock := os.Getenv("REX_BLOCK")
			var res ipc.FocusRunResult
			var err error
			if a.client.Ping(ctx) {
				res, err = a.client.FocusRun(ctx, id, viewerBlock)
			} else {
				d := daemon.New(a.cfg, a.store, a.runner)
				res, err = d.FocusRun(ctx, id, viewerBlock)
			}
			if err != nil {
				return runtimeError(err,
					fmt.Sprintf("Run 'dispatch run inspect %s' to check if a rex session has started", id),
					"Run 'dispatch run ls' to view active runs",
				)
			}
			payload := map[string]any{"focused": id, "brought_here": res.BroughtToViewer}
			doc := axi.NewDoc().
				KV("focused", id)
			if res.BroughtToViewer {
				doc = doc.KV("brought_here", "Rex.app Remote Control is off, so the agent's tab is shown in this session")
			}
			doc = doc.
				Help(fmt.Sprintf("Run 'dispatch run inspect %s' to inspect run details", id))
			return a.writeOutput(payload, doc)
		},
	}

	cancelCmd := &cobra.Command{
		Use:     "cancel <run-id>",
		Short:   "Cancel a queued or active run",
		Example: "dispatch run cancel 20261211-120000-github42-ab12",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch run ls' to find a run ID",
			"Run 'dispatch run cancel <run-id>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			id := strings.TrimSpace(args[0])
			var run model.Run
			var err error
			if a.client.Ping(ctx) {
				run, err = a.client.CancelRun(ctx, id)
			} else {
				d := daemon.New(a.cfg, a.store, a.runner)
				run, err = d.CancelRun(ctx, id)
			}
			if err != nil {
				return runtimeError(err,
					"Run 'dispatch run ls' to list active and queued runs",
				)
			}
			hints := []string{
				"Run 'dispatch run ls' to view remaining runs",
			}
			if run.WorktreePath != "" {
				hints = append([]string{fmt.Sprintf("Run 'dispatch run cleanup %s' to return the leased worktree", run.ID)}, hints...)
			}
			doc := runDetailDoc(run, hints...)
			return a.writeOutput(run, doc)
		},
	}

	cleanupCmd := &cobra.Command{
		Use:     "cleanup <run-id>",
		Short:   "Return the leased treehouse worktree for a run",
		Example: "dispatch run cleanup 20261211-120000-github42-ab12",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch run ls' to find a run ID",
			"Run 'dispatch run cleanup <run-id>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			id := strings.TrimSpace(args[0])
			var run model.Run
			var err error
			if a.client.Ping(ctx) {
				run, err = a.client.CleanupRun(ctx, id)
			} else {
				d := daemon.New(a.cfg, a.store, a.runner)
				run, err = d.CleanupRun(ctx, id)
			}
			if err != nil {
				return runtimeError(err,
					fmt.Sprintf("Run 'dispatch run inspect %s' to inspect worktree state", id),
				)
			}
			doc := runDetailDoc(run,
				"Run 'dispatch run ls' to list runs",
			)
			return a.writeOutput(run, doc)
		},
	}

	var (
		proxyTarget  string
		proxyURLOnly bool
	)
	proxyCmd := &cobra.Command{
		Use:     "proxy <run-id>",
		Short:   "Forward and open a web UI or Lavish board from a run's Rex terminal",
		Example: "dispatch run proxy 20261211-120000-github42-ab12\ndispatch run proxy <run-id> --target 4387 --url-only",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch run ls' to list runs and find a run ID",
			"Run 'dispatch run proxy <run-id>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			run, err := a.loadRun(ctx, args[0])
			if err != nil {
				return err
			}
			target := strings.TrimSpace(proxyTarget)
			if target == "" {
				target = strings.TrimSpace(run.RexBlockID)
			}
			if target == "" {
				return runtimeError(
					fmt.Errorf("run %s has no rex block ID and --target was not provided", run.ID),
					fmt.Sprintf("Run 'dispatch run proxy %s --target <port-or-url>' to forward an explicit port or URL", run.ID),
					fmt.Sprintf("Run 'dispatch run inspect %s' to check run status", run.ID),
				)
			}

			url, err := a.rex.ForwardOpen(ctx, run.RexHost, target, proxyURLOnly)
			if err != nil {
				return runtimeError(err,
					fmt.Sprintf("Run 'dispatch run inspect %s' to inspect the run's Rex session", run.ID),
					fmt.Sprintf("Run 'dispatch run proxy %s --target <port-or-url>' to specify a port or URL explicitly", run.ID),
				)
			}

			payload := map[string]any{
				"run_id":   run.ID,
				"rex_host": run.RexHost,
				"target":   target,
				"url_only": proxyURLOnly,
				"url":      url,
			}
			fields := [][2]any{
				{"run_id", run.ID},
				{"target", target},
				{"url_only", proxyURLOnly},
			}
			if run.RexHost != "" {
				fields = append(fields, [2]any{"rex_host", run.RexHost})
			}
			if url != "" {
				fields = append(fields, [2]any{"url", url})
			}
			doc := axi.NewDoc().
				Object("proxy", fields).
				Help(
					fmt.Sprintf("Run 'dispatch run inspect %s' to view run metadata", run.ID),
					fmt.Sprintf("Run 'dispatch run focus %s' to focus the agent terminal", run.ID),
				)
			return a.writeOutput(payload, doc)
		},
	}
	proxyCmd.Flags().StringVar(&proxyTarget, "target", "", "Port, remote localhost URL, or Rex block ID to forward (default=run's Rex block ID)")
	proxyCmd.Flags().BoolVar(&proxyURLOnly, "url-only", false, "Print the forwarded local URL without opening a browser")

	resumeCmd := &cobra.Command{
		Use:     "resume <run-id>",
		Short:   "Resume a failed run in its preserved worktree",
		Example: "dispatch run resume 20261211-120000-github42-ab12\ndispatch run resume <run-id> --json",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch run ls' to find a failed run ID",
			"Run 'dispatch run resume <run-id>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			id := strings.TrimSpace(args[0])
			if err := a.ensureDaemon(ctx); err != nil {
				return runtimeError(err,
					"Run 'dispatch daemon start' to start the background scheduler",
					fmt.Sprintf("Run 'dispatch run inspect %s' to inspect run state", id),
				)
			}
			run, err := a.client.ResumeRun(ctx, id)
			if err != nil {
				return runtimeError(err,
					fmt.Sprintf("Run 'dispatch run inspect %s' to inspect run status and worktree", id),
					"Run 'dispatch run ls' to list all runs",
				)
			}
			doc := runDetailDoc(run,
				fmt.Sprintf("Run 'dispatch run focus %s' to focus the resumed agent terminal", run.ID),
				fmt.Sprintf("Run 'dispatch run inspect %s' to view transitions and artifacts", run.ID),
			)
			return a.writeOutput(run, doc)
		},
	}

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
				KV("log_path", axi.CollapseHome(logPath)).
				Table("logs", cols, rows).
				Help(hints...)
			return a.writeDoc(doc)
		},
	}
	logsCmd.Flags().IntVar(&logsLines, "lines", 50, "Number of most recent log entries to show (0 for all)")
	logsCmd.Flags().BoolVar(&logsFull, "full", false, "Include full command, stdout, stderr, and details columns")

	cmd.AddCommand(startCmd, lsCmd, inspectCmd, logsCmd, focusCmd, resumeCmd, proxyCmd, cancelCmd, cleanupCmd)
	return cmd
}

func (a *app) newQueueCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "queue",
		Short:   "View and reprioritize queued runs",
		Example: "dispatch queue ls\ndispatch queue reprioritize <run-id> --priority critical",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}

	var lsFields string
	lsCmd := &cobra.Command{
		Use:     "ls",
		Short:   "List queued runs ordered by priority",
		Example: "dispatch queue ls\ndispatch queue ls --fields id,project,priority,status",
		Args:    exactArgs(0, "dispatch queue ls accepts no arguments", "Run 'dispatch queue ls'"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			var runs []model.Run
			var err error
			if a.client.Ping(ctx) {
				runs, err = a.client.ListRuns(ctx, "", model.RunQueued)
			} else {
				runs, err = a.store.ListQueuedRuns()
			}
			if err != nil {
				return runtimeError(err, "Run 'dispatch daemon status' to inspect daemon state")
			}
			if a.jsonOut {
				return a.writeJSON(runs)
			}
			allCols := []string{"id", "project", "issue", "task", "harness", "host", "priority", "status", "msg", "created"}
			allRows := make([][]string, 0, len(runs))
			for _, r := range runs {
				allRows = append(allRows, []string{
					r.ID,
					r.Project,
					r.IssueID,
					string(r.Task),
					r.Harness,
					r.RequestedHost,
					string(r.Priority),
					string(r.Status),
					r.StatusMsg,
					shortTime(r.CreatedAt),
				})
			}
			cols, rows, err := axi.FilterColumns(allCols, allRows, lsFields)
			if err != nil {
				return usageError(err.Error(),
					"Run 'dispatch queue ls --fields id,project,priority,status'",
					"Run 'dispatch queue ls' to show all fields",
				)
			}
			hints := []string{"Run 'dispatch run start --project <name> --issue <id> --harness claude' to enqueue a run"}
			if len(runs) > 0 {
				hints = append([]string{
					fmt.Sprintf("Run 'dispatch queue reprioritize %s --priority critical' to bump priority", runs[0].ID),
					fmt.Sprintf("Run 'dispatch run cancel %s' to remove from queue", runs[0].ID),
				}, hints...)
			}
			doc := axi.NewDoc().Table("queue", cols, rows).Help(hints...)
			return a.writeDoc(doc)
		},
	}
	lsCmd.Flags().StringVar(&lsFields, "fields", "", "Comma-separated columns (id,project,issue,task,harness,host,priority,status,msg,created)")

	var prioFlag string
	reprioCmd := &cobra.Command{
		Use:     "reprioritize <run-id>",
		Short:   "Change the priority of a queued run",
		Example: "dispatch queue reprioritize 20261211-120000-github42-ab12 --priority critical",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch queue ls' to list queued runs",
			"Run 'dispatch queue reprioritize <run-id> --priority high'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			id := strings.TrimSpace(args[0])
			prio := model.Priority(strings.ToLower(strings.TrimSpace(prioFlag)))
			if prio == "" {
				return usageError("missing required flag --priority (valid: critical, high, normal, low)",
					fmt.Sprintf("Run 'dispatch queue reprioritize %s --priority critical'", id),
					fmt.Sprintf("Run 'dispatch queue reprioritize %s --priority high'", id),
				)
			}
			if !model.ValidPriority(prio) {
				return usageError(
					fmt.Sprintf("invalid --priority %q (valid: critical, high, normal, low)", prioFlag),
					fmt.Sprintf("Run 'dispatch queue reprioritize %s --priority high'", id),
				)
			}

			var run model.Run
			var err error
			if a.client.Ping(ctx) {
				run, err = a.client.ReprioritizeRun(ctx, id, prio)
			} else {
				d := daemon.New(a.cfg, a.store, a.runner)
				run, err = d.ReprioritizeRun(ctx, id, prio)
			}
			if err != nil {
				return runtimeError(err,
					"Run 'dispatch queue ls' to view currently queued runs",
				)
			}
			doc := runDetailDoc(run,
				"Run 'dispatch queue ls' to view updated queue order",
			)
			return a.writeOutput(run, doc)
		},
	}
	reprioCmd.Flags().StringVar(&prioFlag, "priority", "", "New priority (critical|high|normal|low, required)")

	cmd.AddCommand(lsCmd, reprioCmd)
	return cmd
}

func (a *app) newArtifactCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "artifact",
		Short:   "List and open run artifacts",
		Example: "dispatch artifact ls\ndispatch artifact open <run-id>",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}

	var (
		lsProject string
		lsRun     string
		lsFields  string
	)
	lsCmd := &cobra.Command{
		Use:     "ls",
		Short:   "List captured design and run artifacts",
		Example: "dispatch artifact ls\ndispatch artifact ls --project app\ndispatch artifact ls --run <run-id> --fields run_id,kind,title,path",
		Args:    exactArgs(0, "dispatch artifact ls accepts no positional arguments", "Run 'dispatch artifact ls'"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			if strings.TrimSpace(lsRun) != "" {
				if r, err := a.store.GetRun(strings.TrimSpace(lsRun)); err == nil {
					_, _ = a.store.SyncRunArtifacts(r)
				}
			} else if runs, err := a.store.ListRuns(store.RunFilter{Project: strings.TrimSpace(lsProject), Limit: 50}); err == nil {
				for _, r := range runs {
					_, _ = a.store.SyncRunArtifacts(r)
				}
			}

			artifacts, err := a.store.ListArtifacts(strings.TrimSpace(lsProject), strings.TrimSpace(lsRun))
			if err != nil {
				return runtimeError(fmt.Errorf("list artifacts: %w", err),
					"Run 'dispatch run ls' to inspect runs",
				)
			}
			if a.jsonOut {
				return a.writeJSON(artifacts)
			}

			allCols := []string{"id", "run_id", "project", "kind", "title", "path", "created"}
			allRows := make([][]string, 0, len(artifacts))
			for _, art := range artifacts {
				allRows = append(allRows, []string{
					art.ID,
					art.RunID,
					art.Project,
					art.Kind,
					art.Title,
					axi.CollapseHome(art.Path),
					shortTime(art.CreatedAt),
				})
			}
			cols, rows, err := axi.FilterColumns(allCols, allRows, lsFields)
			if err != nil {
				return usageError(err.Error(),
					"Run 'dispatch artifact ls --fields run_id,kind,title,path'",
					"Run 'dispatch artifact ls' to show all fields",
				)
			}

			hints := []string{"Run 'dispatch run ls' to list runs"}
			if len(artifacts) > 0 {
				hints = append([]string{
					fmt.Sprintf("Run 'dispatch artifact open %s' to open %s", artifacts[0].RunID, artifacts[0].Title),
				}, hints...)
			}
			doc := axi.NewDoc().Table("artifacts", cols, rows).Help(hints...)
			return a.writeDoc(doc)
		},
	}
	lsCmd.Flags().StringVar(&lsProject, "project", "", "Filter by project name")
	lsCmd.Flags().StringVar(&lsRun, "run", "", "Filter by run ID")
	lsCmd.Flags().StringVar(&lsFields, "fields", "", "Comma-separated columns (id,run_id,project,kind,title,path,created)")

	var (
		openFile   string
		openLavish bool
	)
	openCmd := &cobra.Command{
		Use:     "open <run-id>",
		Short:   "Open a run artifact in the browser, editor, or lavish-axi",
		Example: "dispatch artifact open <run-id>\ndispatch artifact open <run-id> --file design.html --lavish",
		Args: exactArgs(1, "missing required argument <run-id>",
			"Run 'dispatch artifact ls' to list available artifacts",
			"Run 'dispatch artifact open <run-id>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			run, err := a.loadRun(ctx, args[0])
			if err != nil {
				return err
			}
			_, _ = a.store.SyncRunArtifacts(run)
			artifacts, err := a.store.ListArtifacts("", run.ID)
			if err != nil {
				return runtimeError(err, fmt.Sprintf("Run 'dispatch artifact ls --run %s'", run.ID))
			}

			targetPath := selectArtifactPath(artifacts, run.ArtifactDir, strings.TrimSpace(openFile))
			if targetPath == "" {
				return runtimeError(fmt.Errorf("no artifacts found for run %s", run.ID),
					fmt.Sprintf("Run 'dispatch run inspect %s' to check run status and artifact directory", run.ID),
					"Run 'dispatch artifact ls' to list all available artifacts",
				)
			}

			ext := strings.ToLower(filepath.Ext(targetPath))
			opener := "xdg-open"
			if runtime.GOOS == "darwin" {
				opener = "open"
			}
			if openLavish && (ext == ".html" || ext == ".htm") {
				opener = "lavish-axi"
			}

			if _, stderr, rerr := a.runner.Run(ctx, "", opener, targetPath); rerr != nil {
				msg := strings.TrimSpace(string(stderr))
				if msg != "" {
					rerr = fmt.Errorf("%s %s failed: %s", opener, targetPath, msg)
				}
				return runtimeError(rerr,
					fmt.Sprintf("Run 'dispatch artifact ls --run %s' to view artifact paths", run.ID),
				)
			}

			payload := map[string]any{
				"run_id": run.ID,
				"path":   targetPath,
				"opener": opener,
			}
			doc := axi.NewDoc().
				Object("opened", [][2]any{
					{"run_id", run.ID},
					{"path", axi.CollapseHome(targetPath)},
					{"opener", opener},
				}).
				Help(fmt.Sprintf("Run 'dispatch run inspect %s' to view run metadata", run.ID))
			return a.writeOutput(payload, doc)
		},
	}
	openCmd.Flags().StringVar(&openFile, "file", "", "Specific artifact filename or path to open")
	openCmd.Flags().BoolVar(&openLavish, "lavish", false, "Open HTML artifacts via lavish-axi")

	cmd.AddCommand(lsCmd, openCmd)
	return cmd
}

func (a *app) newHarnessCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "harness",
		Short:   "Manage and detect coding agent harnesses and account profiles",
		Example: "dispatch harness ls\ndispatch harness toggle claude-work --disable\ndispatch harness add claude-work --adapter claude --env CLAUDE_CONFIG_DIR=~/.claude-work",
		Args:    groupArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a.renderHelp(cmd)
			return nil
		},
	}

	var (
		lsHost   string
		lsFields string
	)
	lsCmd := &cobra.Command{
		Use:     "ls",
		Short:   "List detected harnesses, account profiles, models, and effort tiers",
		Example: "dispatch harness ls\ndispatch harness ls --host worker1 --json",
		Args:    exactArgs(0, "dispatch harness ls accepts no positional arguments", "Run 'dispatch harness ls'"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			host := strings.TrimSpace(lsHost)
			var list []harness.HarnessInfo
			var err error
			if host == "" || strings.EqualFold(host, "local") {
				list = a.harnesses.DetectLocal(ctx)
			} else {
				sshTarget, _ := a.hosts.ResolveTarget(host)
				list, err = a.harnesses.DetectRemote(ctx, sshTarget)
				if err != nil {
					return runtimeError(err,
						"Run 'dispatch host ls' to verify host configuration",
						"Run 'dispatch harness ls' to inspect local harnesses",
					)
				}
			}

			if a.jsonOut {
				return a.writeJSON(list)
			}

			allCols := []string{"name", "adapter", "binary", "installed", "enabled", "auto_detected", "default_model", "models", "efforts"}
			allRows := make([][]string, 0, len(list))
			for _, h := range list {
				allRows = append(allRows, []string{
					h.Name,
					h.Adapter,
					h.Binary,
					strconv.FormatBool(h.Installed),
					strconv.FormatBool(h.Enabled),
					strconv.FormatBool(h.AutoDetected),
					h.DefaultModel,
					strings.Join(h.Models, " "),
					strings.Join(h.Efforts, " "),
				})
			}
			cols, rows, err := axi.FilterColumns(allCols, allRows, lsFields)
			if err != nil {
				return usageError(err.Error(),
					"Run 'dispatch harness ls --fields name,adapter,installed,enabled,default_model'",
					"Run 'dispatch harness ls' to show all fields",
				)
			}

			doc := axi.NewDoc().
				Table("harnesses", cols, rows).
				Help(
					"Run 'dispatch harness toggle <name> --disable' to enable or disable a harness profile",
					"Run 'dispatch harness add <name> --adapter claude --env CLAUDE_CONFIG_DIR=~/.claude-work' to add a profile",
					"Run 'dispatch run start --project <name> --issue <id> --harness claude' to dispatch with a harness",
				)
			return a.writeDoc(doc)
		},
	}
	lsCmd.Flags().StringVar(&lsHost, "host", "", "Target host alias to probe (default=local)")
	lsCmd.Flags().StringVar(&lsFields, "fields", "", "Comma-separated columns (name,adapter,binary,installed,enabled,auto_detected,default_model,models,efforts)")

	var (
		toggleEnable  bool
		toggleDisable bool
	)
	toggleCmd := &cobra.Command{
		Use:     "toggle <name>",
		Short:   "Enable or disable a harness or account profile",
		Example: "dispatch harness toggle claude-work\ndispatch harness toggle claude-work --disable\ndispatch harness toggle claude-work --enable",
		Args: exactArgs(1, "missing required argument <name>",
			"Run 'dispatch harness ls' to list available harnesses and profiles",
			"Run 'dispatch harness toggle <name>'",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			name := strings.TrimSpace(args[0])
			if toggleEnable && toggleDisable {
				return usageError(
					"cannot combine --enable and --disable",
					fmt.Sprintf("Run 'dispatch harness toggle %s --enable'", name),
					fmt.Sprintf("Run 'dispatch harness toggle %s --disable'", name),
				)
			}
			hc, ok := a.harnesses.Get(name)
			if !ok {
				return runtimeError(
					fmt.Errorf("unknown harness %q", name),
					"Run 'dispatch harness ls' to list available harnesses and profiles",
				)
			}
			enabled := hc.Disabled
			if toggleEnable {
				enabled = true
			} else if toggleDisable {
				enabled = false
			}
			if err := a.harnesses.SetEnabled(name, enabled); err != nil {
				return runtimeError(err,
					"Run 'dispatch harness ls' to inspect available harnesses",
				)
			}

			payload := map[string]any{
				"name":    name,
				"enabled": enabled,
			}
			doc := axi.NewDoc().
				Object("harness", [][2]any{
					{"name", name},
					{"enabled", enabled},
				}).
				Help(
					"Run 'dispatch harness ls' to view all harness profiles",
					fmt.Sprintf("Run 'dispatch harness toggle %s' to switch its enabled state", name),
				)
			return a.writeOutput(payload, doc)
		},
	}
	toggleCmd.Flags().BoolVar(&toggleEnable, "enable", false, "Enable the harness profile")
	toggleCmd.Flags().BoolVar(&toggleDisable, "disable", false, "Disable the harness profile")

	var (
		addAdapter string
		addBinary  string
		addModel   string
		addEnv     []string
	)
	addCmd := &cobra.Command{
		Use:     "add <name>",
		Short:   "Add or update a multi-account harness profile",
		Example: "dispatch harness add claude-work --adapter claude --env CLAUDE_CONFIG_DIR=~/.claude-work\ndispatch harness add codex-team --adapter codex --env CODEX_HOME=~/.codex-team",
		Args: exactArgs(1, "missing required argument <name>",
			"Run 'dispatch harness add claude-work --adapter claude --env CLAUDE_CONFIG_DIR=~/.claude-work'",
			"Run 'dispatch harness ls' to view existing harnesses",
		),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			name := strings.TrimSpace(args[0])
			adapter := strings.ToLower(strings.TrimSpace(addAdapter))
			if adapter == "" {
				return usageError(
					"missing required flag --adapter (valid: claude, agy, codex, pi, opencode)",
					fmt.Sprintf("Run 'dispatch harness add %s --adapter claude'", name),
					"Run 'dispatch harness ls' to view existing harnesses",
				)
			}
			if !validHarnessAdapter(adapter) {
				return usageError(
					fmt.Sprintf("invalid --adapter %q (valid: claude, agy, codex, pi, opencode)", addAdapter),
					fmt.Sprintf("Run 'dispatch harness add %s --adapter claude'", name),
				)
			}

			var envMap map[string]string
			if len(addEnv) > 0 {
				envMap = make(map[string]string, len(addEnv))
				for _, raw := range addEnv {
					k, v, ok := strings.Cut(raw, "=")
					k = strings.TrimSpace(k)
					if !ok || k == "" {
						return usageError(
							fmt.Sprintf("invalid --env %q (expected KEY=VAL)", raw),
							fmt.Sprintf("Run 'dispatch harness add %s --adapter %s --env CLAUDE_CONFIG_DIR=~/.claude-work'", name, adapter),
						)
					}
					envMap[k] = v
				}
			}

			hc := config.HarnessConfig{
				Adapter:      adapter,
				Binary:       strings.TrimSpace(addBinary),
				DefaultModel: strings.TrimSpace(addModel),
				Env:          envMap,
			}
			if err := a.harnesses.UpsertProfile(name, hc); err != nil {
				return runtimeError(err,
					"Run 'dispatch harness ls' to inspect existing harnesses",
				)
			}

			saved, _ := a.harnesses.Get(name)
			resolvedAdapter := strings.TrimSpace(saved.Adapter)
			if resolvedAdapter == "" {
				resolvedAdapter = adapter
			}
			resolvedBinary := strings.TrimSpace(saved.Binary)
			if resolvedBinary == "" {
				resolvedBinary = resolvedAdapter
			}

			payload := map[string]any{
				"name":          name,
				"adapter":       resolvedAdapter,
				"binary":        resolvedBinary,
				"default_model": saved.DefaultModel,
				"enabled":       !saved.Disabled,
				"env":           saved.Env,
			}
			doc := axi.NewDoc().Object("harness", [][2]any{
				{"name", name},
				{"adapter", resolvedAdapter},
				{"binary", resolvedBinary},
				{"default_model", saved.DefaultModel},
				{"enabled", !saved.Disabled},
			})
			if len(saved.Env) > 0 {
				keys := make([]string, 0, len(saved.Env))
				for k := range saved.Env {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				envRows := make([][]string, 0, len(keys))
				for _, k := range keys {
					envRows = append(envRows, []string{k, saved.Env[k]})
				}
				doc.Table("env", []string{"key", "value"}, envRows)
			}
			doc.Help(
				"Run 'dispatch harness ls' to view all harness profiles",
				fmt.Sprintf("Run 'dispatch run start --project <name> --issue <id> --harness %s' to dispatch with this profile", name),
			)
			return a.writeOutput(payload, doc)
		},
	}
	addCmd.Flags().StringVar(&addAdapter, "adapter", "", "Base harness adapter (claude|agy|codex|pi|opencode, required)")
	addCmd.Flags().StringVar(&addBinary, "binary", "", "Override executable binary name or path")
	addCmd.Flags().StringVar(&addModel, "model", "", "Override default model for this profile")
	addCmd.Flags().StringArrayVar(&addEnv, "env", nil, "Environment variable in KEY=VAL form (repeatable)")

	cmd.AddCommand(lsCmd, toggleCmd, addCmd)
	return cmd
}

func (a *app) loadRun(ctx context.Context, id string) (model.Run, error) {
	id = strings.TrimSpace(id)
	if a.client.Ping(ctx) {
		run, err := a.client.GetRun(ctx, id)
		if err == nil {
			return run, nil
		}
	}
	run, err := a.store.GetRun(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Run{}, runtimeError(fmt.Errorf("run %q not found", id),
				"Run 'dispatch run ls' to list all runs",
			)
		}
		return model.Run{}, runtimeError(err, "Run 'dispatch run ls' to list all runs")
	}
	return run, nil
}

func (a *app) defaultHarnessName(ctx context.Context) string {
	installed := a.harnesses.DetectInstalledEnabled(ctx)
	for _, h := range installed {
		if h.Name == "claude" {
			return "claude"
		}
	}
	if len(installed) > 0 {
		return installed[0].Name
	}
	local := a.harnesses.DetectLocal(ctx)
	for _, h := range local {
		if h.Name == "claude" && h.Enabled {
			return "claude"
		}
	}
	for _, h := range local {
		if h.Enabled {
			return h.Name
		}
	}
	return "claude"
}

func (a *app) enabledHarnessNames(ctx context.Context) []string {
	local := a.harnesses.DetectLocal(ctx)
	out := make([]string, 0, len(local))
	for _, h := range local {
		if h.Enabled {
			out = append(out, h.Name)
		}
	}
	return out
}

func validHarnessAdapter(adapter string) bool {
	switch adapter {
	case "claude", "agy", "codex", "pi", "opencode":
		return true
	default:
		return false
	}
}

func (a *app) designHookNames() []string {
	out := make([]string, 0, len(a.cfg.Hooks.Design))
	for _, h := range a.cfg.Hooks.Design {
		out = append(out, h.Name)
	}
	return out
}

func (a *app) deliveryHookNames() []string {
	out := make([]string, 0, len(a.cfg.Hooks.Delivery))
	for _, h := range a.cfg.Hooks.Delivery {
		out = append(out, h.Name)
	}
	return out
}

func containsString(items []string, needle string) bool {
	for _, item := range items {
		if item == needle {
			return true
		}
	}
	return false
}

func validRunStatus(s model.RunStatus) bool {
	switch s {
	case model.RunQueued, model.RunProvisioning, model.RunWorking, model.RunBlocked,
		model.RunIdle, model.RunFinished, model.RunFailed, model.RunCancelled:
		return true
	default:
		return false
	}
}

func selectArtifactPath(artifacts []model.Artifact, artifactDir string, requested string) string {
	if requested != "" {
		for _, a := range artifacts {
			if a.Path == requested || a.Title == requested || filepath.Base(a.Path) == requested {
				return a.Path
			}
		}
		if filepath.IsAbs(requested) {
			return requested
		}
		if artifactDir != "" {
			return filepath.Join(artifactDir, requested)
		}
		return requested
	}
	for _, a := range artifacts {
		ext := strings.ToLower(filepath.Ext(a.Path))
		if ext == ".html" || ext == ".htm" {
			return a.Path
		}
	}
	for _, a := range artifacts {
		if strings.ToLower(filepath.Ext(a.Path)) == ".md" {
			return a.Path
		}
	}
	if len(artifacts) > 0 {
		return artifacts[0].Path
	}
	return ""
}

func runDetailDoc(r model.Run, hints ...string) *axi.Doc {
	fields := [][2]any{
		{"id", r.ID},
		{"project", r.Project},
		{"source", r.Source},
		{"issue", r.IssueID},
		{"title", r.IssueTitle},
		{"task", string(r.Task)},
		{"harness", r.Harness},
		{"subagents", string(r.Subagents)},
		{"requested_host", r.RequestedHost},
		{"priority", string(r.Priority)},
		{"delivery", r.DeliveryMethod},
		{"status", string(r.Status)},
	}
	if r.IdempotencyKey != "" {
		fields = append(fields, [2]any{"idempotency_key", r.IdempotencyKey})
	}
	if r.Model != "" {
		fields = append(fields, [2]any{"model", r.Model})
	}
	if r.DesignHook != "" {
		fields = append(fields, [2]any{"design_hook", r.DesignHook})
	}
	if r.Effort != "" {
		fields = append(fields, [2]any{"effort", r.Effort})
	}
	if r.SubagentsNote != "" {
		fields = append(fields, [2]any{"subagents_note", r.SubagentsNote})
	}
	if r.AssignedHost != "" {
		fields = append(fields, [2]any{"assigned_host", r.AssignedHost})
	}
	if r.StatusMsg != "" {
		fields = append(fields, [2]any{"status_msg", r.StatusMsg})
	}
	if r.ErrorMsg != "" {
		fields = append(fields, [2]any{"error_msg", r.ErrorMsg})
	}
	if r.Branch != "" {
		fields = append(fields, [2]any{"branch", r.Branch})
	}
	if r.WorktreePath != "" {
		fields = append(fields, [2]any{"worktree", axi.CollapseHome(r.WorktreePath)})
	}
	if r.RexHost != "" {
		fields = append(fields, [2]any{"rex_host", r.RexHost})
	}
	if r.RexSessionID != "" {
		fields = append(fields, [2]any{"rex_session", r.RexSessionID})
	}
	if r.RexBlockID != "" {
		fields = append(fields, [2]any{"rex_block", r.RexBlockID})
	}
	if r.RunDir != "" {
		fields = append(fields, [2]any{"run_dir", axi.CollapseHome(r.RunDir)})
		fields = append(fields, [2]any{"debug_log", axi.CollapseHome(debuglog.RunLogPath(r.RunDir))})
	}
	if r.ArtifactDir != "" {
		fields = append(fields, [2]any{"artifact_dir", axi.CollapseHome(r.ArtifactDir)})
	}
	if !r.CreatedAt.IsZero() {
		fields = append(fields, [2]any{"created_at", shortTime(r.CreatedAt)})
	}
	if s := optTimeStr(r.StartedAt); s != "" {
		fields = append(fields, [2]any{"started_at", s})
	}
	if f := optTimeStr(r.FinishedAt); f != "" {
		fields = append(fields, [2]any{"finished_at", f})
	}
	doc := axi.NewDoc().Object("run", fields)
	if len(hints) > 0 {
		doc.Help(hints...)
	}
	return doc
}
