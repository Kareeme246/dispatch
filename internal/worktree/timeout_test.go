package worktree

import (
	"context"
	"strings"
	"testing"
	"time"
)

type deadlineRunner struct {
	fakeRunner
	limits map[string]time.Duration
}

func (r *deadlineRunner) Run(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	joined := strings.Join(args, " ")
	for _, key := range []string{"treehouse get", "git clone", "treehouse return"} {
		if deadline, ok := ctx.Deadline(); ok && strings.Contains(joined, key) {
			r.limits[key] = time.Until(deadline)
		}
	}
	return []byte(`{"path":"/wt"}`), nil, nil
}

func TestSlowRemoteStepsGetLongerLimits(t *testing.T) {
	r := &deadlineRunner{limits: map[string]time.Duration{}}
	m := NewManager(r)
	ctx := context.Background()
	if _, err := m.EnsureRemoteRepo(ctx, "pro16", "pro16", "~/repo", "git@example.com:a/b.git"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Acquire(ctx, "pro16", "pro16", "~/repo", "b", "h"); err != nil {
		t.Fatal(err)
	}
	if err := m.Return(ctx, "pro16", "pro16", "~/repo", "/wt"); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]time.Duration{"git clone": 10 * time.Minute, "treehouse get": 5 * time.Minute, "treehouse return": 30 * time.Second} {
		if got := r.limits[key]; got > want || got < want-5*time.Second {
			t.Errorf("%s limit = %s, want %s", key, got, want)
		}
	}
}
