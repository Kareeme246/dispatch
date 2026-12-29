package execx

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
)

type ownGroupKey struct{}

func OwnProcessGroup(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownGroupKey{}, true)
}

func applyProcessGroup(ctx context.Context, cmd *exec.Cmd) {
	if ctx.Value(ownGroupKey{}) == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
