package model

import (
	"net"
	"strings"
)

func HostDisplayName(name string, hosts []HostMetrics) string {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, "local") || strings.EqualFold(name, "auto") {
		return name
	}
	short := shortHostName(name)
	for _, h := range hosts {
		alias := strings.TrimSpace(h.Alias)
		if alias == "" {
			continue
		}
		if strings.EqualFold(name, alias) || strings.EqualFold(name, h.Host) || strings.EqualFold(short, alias) {
			return alias
		}
	}
	return short
}

func shortHostName(name string) string {
	if idx := strings.LastIndex(name, "@"); idx >= 0 {
		name = name[idx+1:]
	}
	if net.ParseIP(name) != nil {
		return name
	}
	if idx := strings.Index(name, "."); idx > 0 {
		return name[:idx]
	}
	return name
}
