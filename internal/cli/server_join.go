package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/service"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/spf13/cobra"
)

const (
	serviceStartWait = 30 * time.Second
	serverJoinLock   = "server-join.lock"
)

type joinReport struct {
	Version   string   `json:"version"`
	Socket    string   `json:"socket"`
	Harnesses []string `json:"harnesses"`
	Problems  []string `json:"problems"`
	Warnings  []string `json:"warnings"`
}

func (a *app) newServerJoinCmd() *cobra.Command {
	var (
		master string
		check  bool
	)
	cmd := &cobra.Command{
		Use:    "join",
		Short:  "Make this machine a server of a master (run by 'dispatch server setup')",
		Hidden: true,
		Args:   exactArgs(0, "dispatch server join accepts no arguments"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			if !config.ValidMasterID(master) {
				return usageError("a valid --master id is required")
			}
			report, err := a.joinMaster(cmd.Context(), master, check)
			if err != nil {
				return runtimeError(err, "Run 'dispatch daemon logs' on this machine to see why its daemon did not start")
			}
			return a.writeJSON(report)
		},
	}
	cmd.Flags().StringVar(&master, "master", "", "Id of the master to accept")
	cmd.Flags().BoolVar(&check, "check", false, "Only report what is missing")
	return cmd
}

func (a *app) newServerLeaveCmd() *cobra.Command {
	var master string
	cmd := &cobra.Command{
		Use:    "leave",
		Short:  "Stop being a server (run by 'dispatch server remove')",
		Hidden: true,
		Args:   exactArgs(0, "dispatch server leave accepts no arguments"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			if err := a.leaveMaster(cmd.Context(), master); err != nil {
				return runtimeError(err, "Run 'dispatch run ls' on this machine to see its runs")
			}
			return a.writeOutput(map[string]any{"left": true}, axi.NewDoc().KV("left", true))
		},
	}
	cmd.Flags().StringVar(&master, "master", "", "Id of the master to leave")
	return cmd
}

func (a *app) hostService(ctx context.Context) (service.Service, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return service.Service{}, err
	}
	binary, err := os.Executable()
	if err != nil {
		return service.Service{}, err
	}
	return service.Service{
		Runner:  a.runner,
		OS:      runtime.GOOS,
		Home:    home,
		UID:     os.Getuid(),
		Binary:  binary,
		BaseDir: a.cfg.BaseDir,
		Path:    service.LoginPath(ctx, a.runner, home, os.Getenv("SHELL")),
	}, nil
}

func (a *app) reloadConfig() error {
	fresh, err := config.Load(a.cfg.BaseDir)
	if err != nil {
		return err
	}
	fresh.AppVersion, fresh.AppCommit, fresh.AppDate = a.cfg.AppVersion, a.cfg.AppCommit, a.cfg.AppDate
	*a.cfg = *fresh
	return nil
}

func (a *app) joinMaster(ctx context.Context, master string, check bool) (joinReport, error) {
	svc, err := a.hostService(ctx)
	if err != nil {
		return joinReport{}, err
	}
	if err := os.Setenv("PATH", svc.Path); err != nil {
		return joinReport{}, err
	}
	if !check {
		release, err := a.cfg.Lock(serverJoinLock, true)
		if err != nil {
			return joinReport{}, err
		}
		defer release()
		if err := a.reloadConfig(); err != nil {
			return joinReport{}, err
		}
	}
	report := joinReport{Version: a.opts.Version, Socket: a.cfg.SocketPath(), Harnesses: []string{}, Warnings: []string{}}
	report.Problems, err = a.joinProblems(ctx, master, &report)
	if err != nil || check || len(report.Problems) > 0 {
		return report, err
	}
	if err := svc.Stop(ctx); err != nil {
		return report, err
	}
	if err := a.stopDaemon(ctx); err != nil {
		return report, err
	}
	if err := a.cfg.Update(func(c *config.Config) { c.Role, c.PairedMaster = config.RoleServer, master }); err != nil {
		return report, fmt.Errorf("save config: %w", err)
	}
	warnings, err := svc.Start(ctx)
	if err != nil {
		return report, err
	}
	report.Warnings = append(report.Warnings, warnings...)
	return report, a.waitForDaemon(ctx)
}

func (a *app) joinProblems(ctx context.Context, master string, report *joinReport) ([]string, error) {
	problems := []string{}
	if paired := a.cfg.PairedMaster; a.cfg.IsServer() && paired != master {
		problems = append(problems, "it is paired with another master; remove it there first")
	}
	runs, err := a.store.ListRuns(store.RunFilter{})
	if err != nil {
		return nil, err
	}
	own := 0
	for _, run := range runs {
		if run.MasterID != master && (run.Status.IsLive() || run.HasWorkspace()) {
			own++
		}
	}
	if own > 0 {
		problems = append(problems, fmt.Sprintf("it has %d unfinished or kept run(s) of its own; close them there first", own))
	}
	for _, tool := range []string{"git", "rex", "treehouse", "gh"} {
		if _, err := a.runner.LookPath(tool); err != nil {
			problems = append(problems, tool+" is not installed")
		} else if tool == "gh" {
			if _, _, err := a.runner.Run(ctx, "", "gh", "auth", "status"); err != nil {
				problems = append(problems, "gh is not signed in; run 'gh auth login' there")
			}
		}
	}
	for _, info := range a.harnesses.DetectInstalledEnabled(ctx) {
		report.Harnesses = append(report.Harnesses, info.Name)
	}
	if len(report.Harnesses) == 0 {
		problems = append(problems, "no coding agent (claude, codex, agy, pi or opencode) is installed")
	}
	return problems, nil
}

func (a *app) stopDaemon(ctx context.Context) error {
	pid := 0
	if st, err := a.client.Status(ctx); err == nil && st.Running {
		pid = st.PID
		if err := a.client.Stop(ctx); err != nil {
			return fmt.Errorf("stop the running daemon: %w", err)
		}
	} else if !daemon.IsLockHeld(a.cfg) {
		return nil
	}
	return daemon.WaitUntilStopped(ctx, a.cfg, pid, daemon.DefaultStopWait)
}

func (a *app) waitForDaemon(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, serviceStartWait)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for !a.client.Ping(ctx) {
		select {
		case <-ctx.Done():
			return errors.New("the service was installed but its daemon did not answer")
		case <-ticker.C:
		}
	}
	return nil
}

func (a *app) leaveMaster(ctx context.Context, master string) error {
	release, err := a.cfg.Lock(serverJoinLock, true)
	if err != nil {
		return err
	}
	defer release()
	if err := a.reloadConfig(); err != nil {
		return err
	}
	if !a.cfg.IsServer() {
		return nil
	}
	if a.cfg.PairedMaster != master {
		return errors.New("this server is paired with another master")
	}
	runs, err := a.store.ListRuns(store.RunFilter{})
	if err != nil {
		return err
	}
	live := 0
	for _, run := range runs {
		if run.Status != model.RunQueued && run.Status.IsLive() {
			live++
		}
	}
	if live > 0 {
		return fmt.Errorf("this server still has %d unfinished run(s)", live)
	}
	svc, err := a.hostService(ctx)
	if err != nil {
		return err
	}
	if err := svc.Uninstall(ctx); err != nil {
		return err
	}
	if err := a.stopDaemon(ctx); err != nil {
		return err
	}
	return a.cfg.Update(func(c *config.Config) { c.Role, c.PairedMaster = "", "" })
}
