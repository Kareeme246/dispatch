package cli

import (
	"context"
	"os/signal"
	"syscall"

	"github.com/Kareeme246/dispatch/internal/execx"
)

func (a *app) interruptible(parent context.Context) (context.Context, func()) {
	ctx, stop := signal.NotifyContext(parent, syscall.SIGINT, syscall.SIGTERM)
	told := make(chan struct{})
	untold := context.AfterFunc(ctx, func() {
		defer close(told)
		stop()
		a.note("Interrupted; finishing safely. Press Ctrl+C again to quit at once.")
	})
	return execx.OwnProcessGroup(ctx), func() {
		if !untold() {
			<-told
		}
		stop()
	}
}
