package cli

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/trace"
	"github.com/Kareeme246/dispatch/internal/usage"
)

type runTrace struct {
	ID      string           `json:"id"`
	Project string           `json:"project"`
	Issues  []model.RunIssue `json:"issues,omitempty"`
	Host    string           `json:"host,omitempty"`
	Harness string           `json:"harness"`
	Model   string           `json:"model,omitempty"`
	Status  model.RunStatus  `json:"status"`
	Spans   []trace.Span     `json:"spans"`
	Usage   *usage.Usage     `json:"usage,omitempty"`
}

func (a *app) newRunTraceCmd() *cobra.Command {
	var (
		project string
		fields  string
		days    int
	)
	cmd := &cobra.Command{
		Use:     "trace",
		Short:   "Show how long and on which machine runs worked, with the tokens and cost their harness recorded",
		Example: "dispatch run trace\ndispatch run trace --days 30 --project app\ndispatch run trace --days 0 --json",
		Args:    exactArgs(0, "dispatch run trace accepts no positional arguments", "Run 'dispatch run trace'"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if days < 0 {
				return usageError(fmt.Sprintf("invalid --days %d (must be >= 0)", days), "Run 'dispatch run trace --days 7'", "Run 'dispatch run trace --days 0' for all runs")
			}
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			runs, err := a.listRuns(ctx, project, "")
			if err != nil {
				return err
			}
			now := time.Now()
			from := time.Time{}
			if days > 0 {
				from = now.AddDate(0, 0, -days)
			}
			traces := a.traceRuns(runs, from, now)
			used := a.readUsage(ctx, traces)
			if a.jsonOut {
				return a.writeJSON(tracesJSON(traces, used))
			}
			cols, rows, err := axi.FilterColumns(traceCols, traceRows(traces, used), fields)
			if err != nil {
				return usageError(err.Error(), "Run 'dispatch run trace' to show the default fields")
			}
			return a.writeDoc(axi.NewDoc().Table("traces", cols, rows).Help(
				"Run 'dispatch run trace --json' for every working and waiting period of each run",
				"Run 'dispatch run trace --days 0' to include all runs",
			))
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "Filter by project name")
	cmd.Flags().StringVar(&fields, "fields", strings.Join(traceCols, ","), "Comma-separated columns")
	cmd.Flags().IntVar(&days, "days", 7, "How many days to look back (0 for all runs)")
	return cmd
}

func (a *app) traceRuns(runs []model.Run, from, now time.Time) []trace.Trace {
	traces := make([]trace.Trace, 0, len(runs))
	for _, run := range runs {
		events, _ := a.store.ReadEvents(run.RunDir)
		if t := trace.New(run, events, now); t.ShownIn(from, now) {
			traces = append(traces, t)
		}
	}
	sort.SliceStable(traces, func(i, j int) bool { return traces[i].Begin().Before(traces[j].Begin()) })
	return traces
}

func (a *app) readUsage(ctx context.Context, traces []trace.Trace) map[string]usage.Usage {
	reader := usage.NewReader(a.harnesses, a.runner)
	used := make(map[string]usage.Usage, len(traces))
	for _, t := range traces {
		if u, ok := reader.Read(ctx, t.Run); ok {
			used[t.Run.ID] = u
		}
	}
	return used
}

func tracesJSON(traces []trace.Trace, used map[string]usage.Usage) []runTrace {
	out := make([]runTrace, 0, len(traces))
	for _, t := range traces {
		run := t.Run
		item := runTrace{
			ID: run.ID, Project: run.Project, Issues: run.AllIssues(), Host: model.HostDisplayName(run.AssignedHost, nil),
			Harness: run.Harness, Model: run.Model, Status: run.Status, Spans: t.Spans,
		}
		if u, ok := used[run.ID]; ok {
			item.Usage = &u
		}
		out = append(out, item)
	}
	return out
}

var traceCols = []string{"id", "issue", "host", "harness", "status", "started", "worked", "waited", "tokens", "cached", "cost"}

func traceRows(traces []trace.Trace, used map[string]usage.Usage) [][]string {
	rows := make([][]string, 0, len(traces))
	for _, t := range traces {
		tokens, cached, cost, waited := "", "", "", ""
		if u, ok := used[t.Run.ID]; ok {
			tokens, cached = strconv.FormatInt(u.Tokens(), 10), strconv.FormatInt(u.CacheRead, 10)
			if u.CostUSD > 0 {
				cost = fmt.Sprintf("$%.2f", u.CostUSD)
			}
		}
		if spent := t.Time(trace.Waiting); spent > 0 {
			waited = trace.TimeText(spent)
		}
		rows = append(rows, []string{
			t.Run.ID, runIssueColumn(t.Run), model.HostDisplayName(t.Run.AssignedHost, nil), t.Run.Harness, string(t.Run.Status),
			optTimeStr(t.Run.StartedAt), trace.Worked(t), waited, tokens, cached, cost,
		})
	}
	return rows
}
