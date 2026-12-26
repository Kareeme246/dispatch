package model

import "strings"

func (r DispatchRequest) AdditionalContext() string {
	return joinContext(r.Context, r.SubagentsNote)
}

func (r Run) AdditionalContext() string {
	return joinContext(r.Context, r.SubagentsNote)
}

func joinContext(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(strings.ReplaceAll(part, "\r\n", "\n")); part != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, "\n\n")
}
