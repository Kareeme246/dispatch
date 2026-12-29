package link

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/ipc"
)

type State string

const (
	Connecting  State = "connecting"
	Ready       State = "ready"
	Offline     State = "offline"
	NeedsUpdate State = "needs-update"

	helloTimeout   = 15 * time.Second
	changesWait    = 25 * time.Second
	changesTimeout = 40 * time.Second
	backoffBase    = time.Second
	backoffMax     = 60 * time.Second
)

type Status struct {
	Alias   string          `json:"alias"`
	State   State           `json:"state"`
	Detail  string          `json:"detail,omitempty"`
	Version string          `json:"version,omitempty"`
	Epoch   string          `json:"-"`
	Since   time.Time       `json:"since"`
	Server  ipc.ServerState `json:"server"`
}

type Peer interface {
	Cursor(alias string) (epoch string, rev int64, err error)
	Apply(target Target, set ipc.ServerChanges) error
	LinkChanged(status Status)
}

type Options struct {
	Transport Transport
	MasterID  string
	Peer      Peer
	Pause     func(ctx context.Context, d time.Duration) error
}

type Link struct {
	Target Target
	opts   Options
	cancel context.CancelFunc
	done   chan struct{}
	retry  chan struct{}

	mu     sync.Mutex
	status Status
	client *ipc.Client
	reset  context.CancelFunc
}

type OfflineError struct {
	Alias string
	State State
}

func (e *OfflineError) Error() string {
	switch e.State {
	case NeedsUpdate:
		return e.Alias + " runs another version of dispatch; run dispatch server update " + e.Alias
	case Connecting:
		return e.Alias + " is still connecting; try again in a moment"
	default:
		return e.Alias + " is offline; try again when it is back"
	}
}

func Start(ctx context.Context, target Target, opts Options) *Link {
	ctx, cancel := context.WithCancel(ctx)
	l := &Link{
		Target: target,
		opts:   opts,
		cancel: cancel,
		done:   make(chan struct{}),
		retry:  make(chan struct{}, 1),
		status: Status{Alias: target.Alias, State: Connecting, Since: time.Now().UTC()},
	}
	go func() {
		defer close(l.done)
		l.run(ctx)
	}()
	return l
}

func (l *Link) Stop() {
	l.cancel()
	<-l.done
}

func (l *Link) Reconnect() {
	l.mu.Lock()
	reset := l.reset
	l.mu.Unlock()
	select {
	case l.retry <- struct{}{}:
	default:
	}
	if reset != nil {
		reset()
	}
}

func (l *Link) Status() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.status
}

func (l *Link) Client() (*ipc.Client, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.status.State != Ready {
		return nil, &OfflineError{Alias: l.Target.Alias, State: l.status.State}
	}
	return l.client, nil
}

func (l *Link) Update(change func(*ipc.ServerState)) {
	l.mu.Lock()
	change(&l.status.Server)
	status := l.status
	l.mu.Unlock()
	l.opts.Peer.LinkChanged(status)
}

func (l *Link) run(ctx context.Context) {
	for failures := 0; ctx.Err() == nil; {
		select {
		case <-l.retry:
		default:
		}
		served, err := l.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if served {
			failures = 0
			l.enter(Connecting, err)
		} else {
			state := Offline
			if errors.Is(err, errProtocol) {
				state = NeedsUpdate
			}
			l.enter(state, err)
		}
		delay := backoff(failures)
		if failures > 0 && l.opts.Pause == nil {
			delay += time.Duration(rand.Int64N(int64(delay / 4)))
		}
		l.rest(ctx, delay)
		failures++
	}
}

func backoff(failures int) time.Duration {
	return min(backoffBase<<min(failures, 6), backoffMax)
}

func (l *Link) rest(ctx context.Context, d time.Duration) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	woken := make(chan struct{})
	go func() {
		defer close(woken)
		select {
		case <-l.retry:
			cancel()
		case <-ctx.Done():
		}
	}()
	waitFn := l.opts.Pause
	if waitFn == nil {
		waitFn = pause
	}
	_ = waitFn(ctx, d)
	cancel()
	<-woken
}

func pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (l *Link) enter(state State, cause error) {
	l.mu.Lock()
	l.client = nil
	if l.status.State == Ready {
		l.status.Since = time.Now().UTC()
	}
	l.status.State = state
	l.status.Detail = ""
	if cause != nil {
		l.status.Detail = cause.Error()
	}
	status := l.status
	l.mu.Unlock()
	l.opts.Peer.LinkChanged(status)
}

var errProtocol = errors.New("it speaks another protocol version")

func (l *Link) session(ctx context.Context) (served bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	l.mu.Lock()
	l.reset = cancel
	l.mu.Unlock()

	tunnel, err := l.opts.Transport.Open(ctx, l.Target)
	if err != nil {
		return false, err
	}
	defer tunnel.Close()
	stop := context.AfterFunc(ctx, tunnel.Close)
	defer stop()
	go func() {
		select {
		case <-tunnel.Done():
			cancel()
		case <-ctx.Done():
		}
	}()

	client := ipc.NewMasterClient(tunnel.Socket(), l.opts.MasterID)
	hello, err := greet(ctx, client)
	if err != nil {
		return false, l.explain(tunnel, err)
	}
	l.mu.Lock()
	l.status.Version = hello.Version
	l.mu.Unlock()
	if hello.Protocol != ipc.Protocol {
		return false, errProtocol
	}
	for {
		if err := l.sync(ctx, client, served); err != nil {
			return served, l.explain(tunnel, err)
		}
		served = true
	}
}

func greet(ctx context.Context, client *ipc.Client) (ipc.ServerHello, error) {
	ctx, cancel := context.WithTimeout(ctx, helloTimeout)
	defer cancel()
	var hello ipc.ServerHello
	_, err := client.Call(ctx, "server.hello", nil, &hello)
	var refused *ipc.RemoteError
	if errors.As(err, &refused) && strings.Contains(refused.Message, "unknown method") {
		return hello, fmt.Errorf("%w: %s", errProtocol, refused.Message)
	}
	return hello, err
}

func (l *Link) sync(ctx context.Context, client *ipc.Client, wait bool) error {
	epoch, rev, err := l.opts.Peer.Cursor(l.Target.Alias)
	if err != nil {
		return err
	}
	params := ipc.ServerChangesParams{Epoch: epoch, Since: rev}
	if wait {
		params.WaitMS = int(changesWait.Milliseconds())
	}
	callCtx, cancel := context.WithTimeout(ctx, changesTimeout)
	defer cancel()
	var set ipc.ServerChanges
	if _, err := client.Call(callCtx, "server.changes", params, &set); err != nil {
		return err
	}
	if err := l.opts.Peer.Apply(l.Target, set); err != nil {
		return err
	}
	l.mu.Lock()
	if l.status.State != Ready {
		l.status.State, l.status.Since, l.status.Detail = Ready, time.Now().UTC(), ""
	}
	l.client = client
	l.status.Epoch, l.status.Server = set.Epoch, set.ServerState
	status := l.status
	l.mu.Unlock()
	l.opts.Peer.LinkChanged(status)
	return nil
}

func (l *Link) explain(tunnel Tunnel, err error) error {
	select {
	case <-tunnel.Done():
		if cause := tunnel.Err(); cause != nil {
			return cause
		}
		return errors.New("the connection was lost")
	default:
	}
	var refused *ipc.RemoteError
	if errors.As(err, &refused) || errors.Is(err, errProtocol) {
		return err
	}
	return fmt.Errorf("its dispatch daemon is not answering: %w", err)
}
