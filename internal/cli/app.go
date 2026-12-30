package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/hosts"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/resources"
	"github.com/Kareeme246/dispatch/internal/rex"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/tools"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type TUILauncher func(cfg *config.Config, st *store.Store, runner execx.Runner, client *ipc.Client) error

type Options struct {
	BaseDir       string
	Runner        execx.Runner
	Stdout        io.Writer
	Stderr        io.Writer
	Version       string
	Commit        string
	Date          string
	LaunchTUI     TUILauncher
	IsInteractive func() bool
	DetectInstall func(currentVersion string) tools.DetectOptions
	Attach        func(ctx context.Context, argv []string) error
}

type ExitError struct {
	Code   int
	Msg    string
	Hints  []string
	Err    error
	Silent bool
}

func (e *ExitError) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return "command failed"
}

func (e *ExitError) Unwrap() error {
	return e.Err
}

type app struct {
	opts      Options
	stdout    io.Writer
	stderr    io.Writer
	noteMu    sync.Mutex
	baseDir   string
	jsonOut   bool
	headless  bool
	tuiFlag   bool
	cfg       *config.Config
	store     *store.Store
	runner    execx.Runner
	client    *ipc.Client
	hosts     *hosts.Manager
	resources *resources.Client
	harnesses *harness.Registry
	issues    *issues.Registry
	rex       *rex.Client
	tools     *tools.Manager
}

func defaultIsInteractive() bool {
	inTTY := isatty.IsTerminal(os.Stdin.Fd()) || isatty.IsCygwinTerminal(os.Stdin.Fd())
	outTTY := isatty.IsTerminal(os.Stdout.Fd()) || isatty.IsCygwinTerminal(os.Stdout.Fd())
	return inTTY && outTTY
}

func (a *app) isInteractive() bool {
	if a.opts.IsInteractive != nil {
		return a.opts.IsInteractive()
	}
	return defaultIsInteractive()
}

func Execute(args []string, opts Options) int {
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	runner := opts.Runner
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	baseDir := strings.TrimSpace(opts.BaseDir)
	if baseDir == "" {
		baseDir = config.DefaultBaseDir()
	}
	if strings.TrimSpace(opts.Version) == "" {
		opts.Version = "dev"
	}
	if strings.TrimSpace(opts.Commit) == "" {
		opts.Commit = "none"
	}
	if strings.TrimSpace(opts.Date) == "" {
		opts.Date = "unknown"
	}

	a := &app{
		opts:    opts,
		stdout:  stdout,
		stderr:  stderr,
		baseDir: baseDir,
		runner:  runner,
	}
	defer a.close()

	root := a.newRootCmd()
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)

	err := root.Execute()
	if err == nil {
		return 0
	}

	var exitErr *ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.Code
		if code == 0 {
			code = 1
		}
		if !exitErr.Silent {
			a.writeError(exitErr.Error(), exitErr.Hints...)
		}
		return code
	}

	code := 1
	hints := a.fallbackHints(root, args)
	if isUsageError(err) {
		code = 2
	}
	a.writeError(err.Error(), hints...)
	return code
}

func (a *app) initRuntime() error {
	if a.cfg != nil && a.store != nil {
		return nil
	}
	cfg, err := config.Load(a.baseDir)
	if err != nil {
		return runtimeError(fmt.Errorf("load config: %w", err),
			"Check permissions on "+axi.CollapseHome(a.baseDir),
			"Run 'dispatch doctor' to inspect your environment",
		)
	}
	cfg.AppVersion = a.opts.Version
	cfg.AppCommit = a.opts.Commit
	cfg.AppDate = a.opts.Date
	st, err := store.Open(cfg.DBPath(), cfg.RunsDir())
	if err != nil {
		return runtimeError(fmt.Errorf("open state store: %w", err),
			"Check permissions on "+axi.CollapseHome(cfg.DBPath()),
			"Run 'dispatch doctor' to inspect your environment",
		)
	}
	resClient := resources.NewClient(a.runner)
	rexClient := rex.NewClient(a.runner)
	harnessReg := harness.NewRegistry(cfg, a.runner)
	issueReg := issues.NewDefaultRegistry(a.runner, cfg, st)
	hostsMgr := hosts.NewManager(cfg, a.runner, rexClient, resClient, harnessReg)

	a.cfg = cfg
	a.store = st
	a.client = ipc.NewClient(cfg.SocketPath())
	a.resources = resClient
	a.rex = rexClient
	a.harnesses = harnessReg
	a.issues = issueReg
	a.hosts = hostsMgr
	a.tools = a.newToolManager()
	return nil
}

func (a *app) close() {
	if a.store != nil {
		_ = a.store.Close()
		a.store = nil
	}
}

func (a *app) ensureDaemon(ctx context.Context) error {
	if a.client.Ping(ctx) {
		return nil
	}
	if isTestBinary() {
		return fmt.Errorf("daemon is not running on %s", a.cfg.SocketPath())
	}
	return a.client.EnsureRunning(ctx, a.cfg)
}

func (a *app) ensureDaemonBestEffort(ctx context.Context) {
	if a.client.Ping(ctx) || isTestBinary() {
		return
	}
	ensureCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = a.client.EnsureRunning(ensureCtx, a.cfg)
}

func isTestBinary() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return strings.HasSuffix(filepath.Base(exe), ".test")
}

func (a *app) writeDoc(d *axi.Doc) error {
	_, err := d.WriteTo(a.stdout)
	return err
}

func (a *app) writeJSON(v any) error {
	return axi.WriteJSON(a.stdout, v)
}

func (a *app) writeOutput(jsonVal any, doc *axi.Doc) error {
	if a.jsonOut {
		return a.writeJSON(jsonVal)
	}
	return a.writeDoc(doc)
}

func (a *app) writeError(msg string, hints ...string) {
	cleaned := make([]string, 0, len(hints))
	for _, h := range hints {
		h = strings.TrimSpace(h)
		if h != "" {
			cleaned = append(cleaned, h)
		}
	}
	if len(cleaned) == 0 {
		cleaned = []string{
			"Run 'dispatch' to view the current workspace dashboard",
			"Run 'dispatch doctor' to check tools and configuration",
		}
	}
	if a.jsonOut {
		_ = axi.WriteJSON(a.stdout, map[string]any{
			"error": msg,
			"help":  cleaned,
		})
		return
	}
	_, _ = axi.ErrorDoc(msg, cleaned...).WriteTo(a.stdout)
}

func usageError(msg string, hints ...string) *ExitError {
	return &ExitError{
		Code:  2,
		Msg:   msg,
		Hints: hints,
	}
}

func runtimeError(err error, hints ...string) *ExitError {
	msg := "command failed"
	if err != nil {
		msg = err.Error()
	}
	return &ExitError{
		Code:  1,
		Msg:   msg,
		Hints: hints,
		Err:   err,
	}
}

func isUsageError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unknown command") ||
		strings.Contains(msg, "unknown flag") ||
		strings.Contains(msg, "unknown shorthand flag") ||
		strings.Contains(msg, "flag needs an argument") ||
		strings.Contains(msg, "invalid argument") ||
		strings.Contains(msg, "accepts ") ||
		strings.Contains(msg, "requires at least") ||
		strings.Contains(msg, "requires at most")
}

func (a *app) fallbackHints(root *cobra.Command, args []string) []string {
	target, _, err := root.Find(args)
	if err != nil || target == nil {
		target = root
	}
	hints := make([]string, 0, 4)
	if target.HasAvailableSubCommands() {
		for _, sub := range target.Commands() {
			if sub.Hidden || sub.Name() == "help" {
				continue
			}
			hints = append(hints, fmt.Sprintf("Run '%s' to %s", sub.CommandPath(), lowerFirst(sub.Short)))
			if len(hints) >= 3 {
				break
			}
		}
	}
	for _, ex := range parseExamples(target.Example) {
		if len(hints) >= 3 {
			break
		}
		hints = append(hints, "Run '"+ex+"'")
	}
	if len(hints) == 0 {
		hints = append(hints,
			"Run 'dispatch' to view the live dashboard",
			"Run 'dispatch doctor' to check tools and harnesses",
		)
	}
	return hints
}

func (a *app) newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "dispatch",
		Short:         "Dispatch coding agents across hosts, worktrees, and issue trackers.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Example: strings.Join([]string{
			"dispatch",
			"dispatch status",
			"dispatch --headless",
			"dispatch project add /path/to/repo",
			"dispatch run start --project app --issue github:42 --harness claude",
		}, "\n"),
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageError(
					fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath()),
					"Run 'dispatch status' to view the live dashboard",
					"Run 'dispatch project ls' to list registered projects",
					"Run 'dispatch run ls' to list agent runs",
				)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if a.tuiFlag {
				return a.runTUI(cmd.Context())
			}
			if a.headless || a.jsonOut {
				return a.runHome(cmd.Context())
			}
			if a.isInteractive() && a.opts.LaunchTUI != nil {
				return a.runTUI(cmd.Context())
			}
			return a.runHome(cmd.Context())
		},
	}

	root.CompletionOptions.DisableDefaultCmd = true
	root.PersistentFlags().BoolVar(&a.jsonOut, "json", false, "Output raw JSON instead of TOON")
	root.PersistentFlags().BoolVar(&a.headless, "headless", false, "Print the AXI dashboard instead of launching the TUI")
	root.PersistentFlags().StringVar(&a.baseDir, "base-dir", a.baseDir, "Override dispatch state directory")
	root.Flags().BoolVar(&a.tuiFlag, "tui", false, "Launch the interactive TUI")

	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		hints := commandCorrectiveHints(cmd)
		return usageError(err.Error(), hints...)
	})

	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		a.renderHelp(cmd)
	})

	helpCmd := &cobra.Command{
		Use:     "help [command]",
		Short:   "Show TOON usage for any command",
		Hidden:  true,
		Example: "dispatch help run start",
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				a.renderHelp(root)
				return nil
			}
			target, _, err := root.Find(args)
			if err != nil || target == nil {
				return usageError(
					fmt.Sprintf("unknown command %q", strings.Join(args, " ")),
					"Run 'dispatch' to view the live dashboard",
					"Run 'dispatch project ls' to list registered projects",
				)
			}
			a.renderHelp(target)
			return nil
		},
	}
	root.SetHelpCommand(helpCmd)

	root.AddCommand(
		a.newStatusCmd(),
		a.newDaemonCmd(),
		a.newProjectCmd(),
		a.newHostCmd(),
		a.newServerCmd(),
		a.newIssueCmd(),
		a.newConnectorCmd(),
		a.newRunCmd(),
		a.newSandboxCmd(),
		a.newPruneCmd(),
		a.newQueueCmd(),
		a.newArtifactCmd(),
		a.newHarnessCmd(),
		a.newConfigCmd(),
		a.newToolsCmd(),
		a.newSkillCmd(),
		a.newUpdateCmd(),
		a.newDoctorCmd(),
		a.newTUICmd(),
		a.newVersionCmd(),
	)

	return root
}

func (a *app) renderHelp(cmd *cobra.Command) {
	doc := axi.NewDoc()
	usage := cmd.UseLine()
	if cmd.HasAvailableSubCommands() && !strings.Contains(usage, "[command]") {
		usage = strings.TrimSpace(cmd.CommandPath() + " [command] [flags]")
	}
	doc.KV("usage", usage)
	desc := strings.TrimSpace(cmd.Short)
	if desc == "" {
		desc = "Dispatch CLI command."
	}
	doc.KV("description", desc)

	if cmd.HasAvailableSubCommands() {
		cmds := make([]string, 0)
		for _, sub := range cmd.Commands() {
			if sub.Hidden || sub.Name() == "help" {
				continue
			}
			cmds = append(cmds, fmt.Sprintf("%s - %s", sub.Name(), sub.Short))
		}
		if len(cmds) > 0 {
			doc.List("commands", cmds)
		}
	}

	flags := collectFlags(cmd)
	if len(flags) > 0 {
		doc.List("flags", flags)
	}

	examples := parseExamples(cmd.Example)
	if len(examples) > 0 {
		doc.List("examples", examples)
	}

	_, _ = doc.WriteTo(a.stdout)
}

func collectFlags(cmd *cobra.Command) []string {
	out := make([]string, 0)
	seen := make(map[string]bool)
	addSet := func(fs *pflag.FlagSet) {
		if fs == nil {
			return
		}
		fs.VisitAll(func(f *pflag.Flag) {
			if f.Hidden || f.Name == "help" || seen[f.Name] {
				return
			}
			seen[f.Name] = true
			spec := "--" + f.Name
			if f.Shorthand != "" {
				spec = "-" + f.Shorthand + ", " + spec
			}
			if f.Value.Type() != "bool" {
				spec += " <" + flagTypeLabel(f.Value.Type()) + ">"
			}
			out = append(out, fmt.Sprintf("%s - %s", spec, f.Usage))
		})
	}
	addSet(cmd.LocalFlags())
	addSet(cmd.InheritedFlags())
	return out
}

func flagTypeLabel(t string) string {
	switch t {
	case "string", "stringArray", "stringSlice":
		return "value"
	case "int", "int64":
		return "number"
	default:
		return t
	}
}

func parseExamples(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func commandCorrectiveHints(cmd *cobra.Command) []string {
	hints := make([]string, 0, 3)
	for _, ex := range parseExamples(cmd.Example) {
		hints = append(hints, "Run '"+ex+"'")
		if len(hints) >= 2 {
			break
		}
	}
	if cmd.HasAvailableSubCommands() {
		for _, sub := range cmd.Commands() {
			if sub.Hidden || sub.Name() == "help" {
				continue
			}
			hints = append(hints, fmt.Sprintf("Run '%s' to %s", sub.CommandPath(), lowerFirst(sub.Short)))
			if len(hints) >= 3 {
				break
			}
		}
	}
	if len(hints) == 0 {
		hints = append(hints, "Run 'dispatch' to view the live dashboard")
	}
	return hints
}

func exactArgs(n int, missingMsg string, hints ...string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != n {
			msg := missingMsg
			if len(args) > n {
				msg = fmt.Sprintf("too many arguments for %s (expected %d, got %d)", cmd.CommandPath(), n, len(args))
			}
			h := hints
			if len(h) == 0 {
				h = commandCorrectiveHints(cmd)
			}
			return usageError(msg, h...)
		}
		return nil
	}
}

func groupArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return usageError(
			fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath()),
			commandCorrectiveHints(cmd)...,
		)
	}
	return nil
}

func lowerFirst(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func shortTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func optTimeStr(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func formatPct(v float64) string {
	return fmt.Sprintf("%.0f", v)
}
