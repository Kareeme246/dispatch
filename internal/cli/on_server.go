package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

func (a *app) onServer(ctx context.Context, alias string, args ...string) error {
	hc, known := a.hosts.Find(alias)
	if !known || !hc.Server {
		return runtimeError(fmt.Errorf("%s is not set up as a server", alias), fmt.Sprintf("Run 'dispatch server setup %s' first", alias))
	}
	if !a.isInteractive() {
		return runtimeError(errors.New("this command needs a terminal"), fmt.Sprintf("Run 'dispatch %s' on %s in a terminal yourself", strings.Join(args, " "), hc.Alias))
	}
	target, _ := a.hosts.ResolveSSHTarget(ctx, hc.Alias)
	err := a.attach(ctx, serverCommand(target, args))
	var ended *exec.ExitError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ended) && ended.ExitCode() != 255:
		return &ExitError{Code: ended.ExitCode(), Msg: err.Error(), Silent: true}
	default:
		return runtimeError(fmt.Errorf("the connection to %s failed: %w", hc.Alias, err), fmt.Sprintf("Check that 'ssh %s' works", target))
	}
}

func serverCommand(target string, args []string) []string {
	script := `exec "$HOME/.local/bin/dispatch"`
	for _, arg := range args {
		script += " " + shellWord(arg)
	}
	return []string{"ssh", "-t", "-o", "ForwardAgent=no", "-o", "ConnectTimeout=10", "--", target, "sh -c " + shellWord(script)}
}
