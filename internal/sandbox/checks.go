package sandbox

import (
	"fmt"
	"strings"
)

type CheckResult struct {
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"`
	Missing bool   `json:"-"`
}

func passed(id, message string) CheckResult {
	return CheckResult{ID: id, OK: true, Message: message}
}

func failed(id, message, fix string) CheckResult {
	return CheckResult{ID: id, Message: message, Fix: fix}
}

func missing(id, message, fix string) CheckResult {
	return CheckResult{ID: id, Message: message, Fix: fix, Missing: true}
}

func (c CheckResult) Problem() string {
	if c.OK {
		return ""
	}
	if c.Fix == "" {
		return c.Message
	}
	return fmt.Sprintf("%s; %s", c.Message, c.Fix)
}

func Problem(results []CheckResult) string {
	for _, result := range results {
		if !result.OK {
			return result.Problem()
		}
	}
	if len(results) == 0 {
		return "the sandbox was not checked"
	}
	return ""
}

func atLeast(version, minimum string) bool {
	var have, want [3]int
	if n, _ := fmt.Sscanf(strings.TrimPrefix(version, "v"), "%d.%d.%d", &have[0], &have[1], &have[2]); n != 3 {
		return false
	}
	_, _ = fmt.Sscanf(minimum, "%d.%d.%d", &want[0], &want[1], &want[2])
	for i := range have {
		if have[i] != want[i] {
			return have[i] > want[i]
		}
	}
	return true
}
