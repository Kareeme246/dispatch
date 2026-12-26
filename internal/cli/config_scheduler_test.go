package cli

import (
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
)

func TestSchedulerLimitSettings(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	for _, set := range [][2]string{{maxConcurrentKey, "4"}, {hostLimitPrefix + "pro16", "6"}, {hostLimitPrefix + "local", "0"}} {
		apply, _, err := schedulerSetting(set[0], set[1])
		if err != nil {
			t.Fatalf("%v: %v", set, err)
		}
		if err := cfg.Update(apply); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := config.Load(cfg.BaseDir)
	if err != nil || saved.Scheduler.MaxConcurrentPerHost != 4 || hostLimitsText(saved.Scheduler.HostLimits) != "local=0, pro16=6" {
		t.Fatalf("saved %+v err=%v", saved.Scheduler, err)
	}
	apply, _, err := schedulerSetting(hostLimitPrefix+"local", "default")
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(apply); err != nil {
		t.Fatal(err)
	}
	if saved, _ = config.Load(cfg.BaseDir); hostLimitsText(saved.Scheduler.HostLimits) != "pro16=6" {
		t.Fatalf("limit was not removed: %v", saved.Scheduler.HostLimits)
	}
	for _, bad := range [][2]string{{maxConcurrentKey, "0"}, {maxConcurrentKey, "x"}, {hostLimitPrefix + "pro16", "-1"}} {
		if _, _, err := schedulerSetting(bad[0], bad[1]); err == nil {
			t.Errorf("%v should be rejected", bad)
		}
	}
}
