package model

import (
	"fmt"
	"strings"
)

func NormalizeIssueSource(source string) string {
	return strings.ToLower(strings.TrimSpace(source))
}

func NormalizeIssueID(id string) string {
	return strings.TrimPrefix(strings.TrimSpace(id), "#")
}

func (ri RunIssue) Normalized() RunIssue {
	return RunIssue{
		Source: NormalizeIssueSource(ri.Source),
		ID:     NormalizeIssueID(ri.ID),
		Title:  strings.TrimSpace(ri.Title),
		URL:    strings.TrimSpace(ri.URL),
	}
}

func (ri RunIssue) Key() string {
	n := ri.Normalized()
	return n.Source + ":" + strings.ToLower(n.ID)
}

func (ri RunIssue) Ref() string {
	n := ri.Normalized()
	return IssueRef(n.Source, n.ID)
}

func DeduplicateRunIssues(items []RunIssue) []RunIssue {
	if len(items) == 0 {
		return nil
	}
	indexByKey := make(map[string]int, len(items))
	out := make([]RunIssue, 0, len(items))
	for _, raw := range items {
		it := raw.Normalized()
		if it.ID == "" {
			continue
		}
		key := it.Key()
		if idx, exists := indexByKey[key]; exists {
			if out[idx].Title == "" && it.Title != "" {
				out[idx].Title = it.Title
			}
			if out[idx].URL == "" && it.URL != "" {
				out[idx].URL = it.URL
			}
			continue
		}
		indexByKey[key] = len(out)
		out = append(out, it)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func NormalizeDispatchIssues(req DispatchRequest) []RunIssue {
	defaultSrc := NormalizeIssueSource(req.Source)
	primaryID := NormalizeIssueID(req.IssueID)
	primaryTitle := strings.TrimSpace(req.IssueTitle)

	raw := make([]RunIssue, 0, len(req.Issues)+1)
	if len(req.Issues) == 0 {
		if primaryID != "" {
			raw = append(raw, RunIssue{
				Source: defaultSrc,
				ID:     primaryID,
				Title:  primaryTitle,
			})
		}
		return DeduplicateRunIssues(raw)
	}

	if primaryID != "" {
		found := false
		for _, item := range req.Issues {
			n := item.Normalized()
			if strings.EqualFold(n.ID, primaryID) && (n.Source == defaultSrc || n.Source == "" || defaultSrc == "") {
				found = true
				break
			}
		}
		if !found {
			raw = append(raw, RunIssue{
				Source: defaultSrc,
				ID:     primaryID,
				Title:  primaryTitle,
			})
		}
	}

	for i, item := range req.Issues {
		n := item.Normalized()
		if n.ID == "" {
			continue
		}
		if n.Source == "" && (primaryID == "" || strings.EqualFold(n.ID, primaryID)) {
			n.Source = defaultSrc
		}
		if i == 0 && n.Title == "" && primaryTitle != "" && (primaryID == "" || strings.EqualFold(n.ID, primaryID)) {
			n.Title = primaryTitle
		}
		raw = append(raw, n)
	}
	return DeduplicateRunIssues(raw)
}

func (r Run) AllIssues() []RunIssue {
	if len(r.Issues) > 0 {
		items := DeduplicateRunIssues(r.Issues)
		if len(items) > 0 {
			if items[0].Source == "" && strings.EqualFold(items[0].ID, NormalizeIssueID(r.IssueID)) {
				items[0].Source = NormalizeIssueSource(r.Source)
			}
			if items[0].Title == "" && strings.EqualFold(items[0].ID, NormalizeIssueID(r.IssueID)) {
				items[0].Title = strings.TrimSpace(r.IssueTitle)
			}
			return items
		}
	}
	id := NormalizeIssueID(r.IssueID)
	if id == "" {
		return nil
	}
	return []RunIssue{{
		Source: NormalizeIssueSource(r.Source),
		ID:     id,
		Title:  strings.TrimSpace(r.IssueTitle),
	}}
}

func (r Run) IsMultiIssue() bool {
	return len(r.AllIssues()) > 1
}

func (r Run) AdditionalIssueCount() int {
	n := len(r.AllIssues()) - 1
	if n < 0 {
		return 0
	}
	return n
}

func (r Run) IssueRefs() []string {
	all := r.AllIssues()
	if len(all) == 0 {
		return nil
	}
	refs := make([]string, len(all))
	for i, it := range all {
		refs[i] = it.Ref()
	}
	return refs
}

func (r Run) IssueBadge() string {
	all := r.AllIssues()
	if len(all) == 0 {
		return ""
	}
	primary := all[0].Ref()
	if len(all) == 1 {
		return primary
	}
	return fmt.Sprintf("%s +%d", primary, len(all)-1)
}
