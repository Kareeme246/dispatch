package cli

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
)

const (
	maxConcurrentKey = "scheduler.max_concurrent_per_host"
	hostLimitPrefix  = "scheduler.host_limits."
)

func schedulerSetting(key, val string) (apply func(*config.Config), normalized any, err error) {
	host := strings.TrimPrefix(key, hostLimitPrefix)
	perHost := host != key && host != ""
	if perHost && strings.EqualFold(val, "default") {
		return func(c *config.Config) { delete(c.Scheduler.HostLimits, host) }, "default", nil
	}
	n, perr := strconv.Atoi(val)
	if perr != nil || n < 0 || (!perHost && n == 0) {
		return nil, nil, usageError(
			fmt.Sprintf("invalid run limit %q for %s", val, key),
			"Run 'dispatch config set "+maxConcurrentKey+" 3' to set the limit for every host",
			"Run 'dispatch config set "+hostLimitPrefix+"<host> 5' to set one host's limit (0 takes no new runs, default removes it)",
		)
	}
	if !perHost {
		return func(c *config.Config) { c.Scheduler.MaxConcurrentPerHost = n }, n, nil
	}
	return func(c *config.Config) {
		if c.Scheduler.HostLimits == nil {
			c.Scheduler.HostLimits = make(map[string]int)
		}
		c.Scheduler.HostLimits[host] = n
	}, n, nil
}

func hostLimitsText(limits map[string]int) string {
	if len(limits) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(limits))
	for _, host := range slices.Sorted(maps.Keys(limits)) {
		parts = append(parts, fmt.Sprintf("%s=%d", host, limits[host]))
	}
	return strings.Join(parts, ", ")
}
