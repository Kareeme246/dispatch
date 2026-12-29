package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	MaxExecOutput = 1 << 20
	MaxFilesIn    = 2 << 20

	commandLimit = 10 * time.Second
	startLimit   = 5 * time.Minute
	settleLimit  = 30 * time.Second
	copyLimit    = 60 * time.Second
	pollEvery    = 250 * time.Millisecond
	labelKey     = "dispatch-run"
)

var (
	ErrGone = errors.New("the sandbox no longer exists")

	namePattern  = regexp.MustCompile(`^dsp-[a-z2-7]{6}-[a-z2-7]{8}$`)
	labelPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,61}[A-Za-z0-9])?$`)
	nameEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)
)

type Spec struct {
	Name      string
	RunID     string
	Agent     string
	MustExist bool
}

type Info struct {
	Name    string
	Created time.Time
	Running bool
}

type Limits struct {
	Files      int
	FileBytes  int64
	TotalBytes int64
}

var ArtifactLimits = Limits{Files: 200, FileBytes: 20 << 20, TotalBytes: 200 << 20}

type Stream interface {
	io.ReadWriteCloser
	Wait() error
}

type Provider interface {
	Check(ctx context.Context, agent string) []CheckResult
	Restart(ctx context.Context, spec Spec) error
	Exec(ctx context.Context, name string, stdin io.Reader, argv ...string) ([]byte, int, error)
	Stream(ctx context.Context, name string, argv ...string) (Stream, error)
	CopyOut(ctx context.Context, name, from, to string, limits Limits) ([]string, error)
	TerminalCommand(name string, argv ...string) ([]string, error)
	Stop(ctx context.Context, name string) error
	Remove(ctx context.Context, name string) error
	List(ctx context.Context) ([]Info, error)
	Blocked(ctx context.Context, name string) ([]string, error)
}

func New(provider model.SandboxProvider, runner Runner, settings func() (config.SandboxConfig, error)) (Provider, error) {
	switch provider {
	case model.SandboxOpenShell:
		return &OpenShell{tool: tool{name: "openshell", runner: runner}, settings: settings, clock: realClock{}}, nil
	case model.SandboxNone:
		return nil, errors.New("this run has no sandbox")
	case model.SandboxDocker:
		return &Docker{tool: tool{name: "sbx", runner: runner}, settings: settings}, nil
	case model.SandboxTart:
		return newTart(runner, settings), nil
	default:
		return nil, fmt.Errorf("unknown sandbox provider %q", provider)
	}
}

func HomePrefix(home string) string {
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	return "dsp-" + shortHash(filepath.Clean(home), 6) + "-"
}

func Name(home, runID string) string {
	return HomePrefix(home) + shortHash(runID, 8)
}

func shortHash(text string, length int) string {
	sum := sha256.Sum256([]byte(text))
	return strings.ToLower(nameEncoding.EncodeToString(sum[:]))[:length]
}

func ValidName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("%q is not the name of a dispatch sandbox", name)
	}
	return nil
}

type clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
