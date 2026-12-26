package config

import "testing"

func TestUpdateChecksEnabledFollowsStoredConfigAndEnv(t *testing.T) {
	t.Setenv(NoUpdateCheckEnv, "")
	cfg := DefaultConfig(t.TempDir())
	if !UpdateChecksEnabled(cfg.BaseDir) {
		t.Fatal("expected checks on without a config file")
	}
	for _, want := range []bool{false, true} {
		cfg.Updates.Check = &want
		if err := cfg.Save(); err != nil {
			t.Fatal(err)
		}
		if got := UpdateChecksEnabled(cfg.BaseDir); got != want {
			t.Fatalf("UpdateChecksEnabled = %v after saving %v", got, want)
		}
	}
	t.Setenv(NoUpdateCheckEnv, "YES")
	if UpdateChecksEnabled(cfg.BaseDir) {
		t.Fatal("expected the environment opt-out to win")
	}
}
