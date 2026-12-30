package config

import (
	"errors"
	"syscall"
	"testing"
)

func TestLockRetriesOnEINTR(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	orig := flock
	t.Cleanup(func() { flock = orig })
	calls := 0
	flock = func(fd int, how int) error {
		calls++
		if calls <= 2 {
			return syscall.EINTR
		}
		return orig(fd, how)
	}
	release, err := cfg.Lock("retry.lock", true)
	if err != nil {
		t.Fatalf("Lock failed after EINTR: %v", err)
	}
	defer release()
	if calls != 3 {
		t.Fatalf("expected 3 flock attempts, got %d", calls)
	}
	if _, err := cfg.Lock("retry.lock", false); !errors.Is(err, ErrLocked) {
		t.Fatalf("expected held lock to return ErrLocked, got %v", err)
	}
	release()
	release2, err := cfg.Lock("retry.lock", false)
	if err != nil {
		t.Fatalf("expected lock after release, got %v", err)
	}
	release2()
}

func TestUpdateKeepsSettingsChangedOnDiskSinceLoad(t *testing.T) {
	dir := t.TempDir()
	held, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	other, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	off := false
	if err := other.Update(func(c *Config) { c.Updates.Check = &off }); err != nil {
		t.Fatal(err)
	}
	if err := held.Update(func(c *Config) { c.UI.IssueMetaStyle = IssueMetaLabel }); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Updates.CheckEnabled() {
		t.Error("updates.check set elsewhere was overwritten")
	}
	if got.UI.IssueMetaStyle != IssueMetaLabel || held.UI.IssueMetaStyle != IssueMetaLabel {
		t.Errorf("issue_meta_style: disk %q, memory %q", got.UI.IssueMetaStyle, held.UI.IssueMetaStyle)
	}
}
