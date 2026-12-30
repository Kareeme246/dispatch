package trace

import (
	"fmt"
	"time"
)

func Worked(traces ...Trace) string {
	var worked, unlogged time.Duration
	started := false
	for _, t := range traces {
		worked += t.Time(Working)
		unlogged += t.Time(Unlogged)
		started = started || t.Started()
	}
	switch {
	case !started:
		return "-"
	case unlogged > 0:
		return "≤" + TimeText(worked+unlogged)
	default:
		return TimeText(worked)
	}
}

func TimeText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 100*time.Hour:
		return fmt.Sprintf("%dh %02dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
}
