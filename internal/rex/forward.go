package rex

import (
	"context"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/execx"
)

type ForwardOptions struct {
	RexHost   string
	SessionID string
	Target    string
	URLOnly   bool
}

type Forward struct {
	URL    string
	cancel context.CancelFunc
	done   <-chan struct{}
}

func (f *Forward) Alive() bool {
	select {
	case <-f.done:
		return false
	default:
		return true
	}
}

func (f *Forward) Done() <-chan struct{} { return f.done }

func (f *Forward) Close() {
	f.cancel()
	<-f.done
}

func (c *Client) StartForward(ctx context.Context, opts ForwardOptions) (*Forward, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	target := strings.TrimSpace(opts.Target)
	if target == "" {
		return nil, fmt.Errorf("forward target is required")
	}
	args := []string{"forward", "open"}
	if opts.URLOnly {
		args = append(args, "--url-only")
	}
	if session := strings.TrimSpace(opts.SessionID); session != "" {
		args = append(args, "-s", session)
	}
	args = append(args, target)

	streamer, ok := c.runner.(execx.StreamRunner)
	if !ok {
		stdout, err := c.run(ctx, opts.RexHost, args...)
		if err != nil {
			return nil, err
		}
		done := make(chan struct{})
		close(done)
		return &Forward{URL: strings.TrimSpace(string(stdout)), cancel: func() {}, done: done}, nil
	}

	fullArgs := c.buildArgs(opts.RexHost, args...)
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stream, err := streamer.StartStream(runCtx, ambientRexVars, c.binary, fullArgs...)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("rex %s failed: %w", strings.Join(fullArgs, " "), err)
	}
	fwd := &Forward{cancel: cancel, done: stream.Done()}
	waitCtx, stopWait := withProbeTimeout(ctx, defaultActionTimeout)
	defer stopWait()
	url, err := stream.FirstLine(waitCtx)
	if err != nil {
		fwd.Close()
		return nil, fmt.Errorf("rex %s failed: %w", strings.Join(fullArgs, " "), err)
	}
	fwd.URL = url
	return fwd, nil
}
