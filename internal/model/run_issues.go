package model

import (
	"errors"
	"fmt"
	"strings"
)

var ErrIssueSourceMissing = errors.New("issue has no source")

func IssueSpec(source, id string) string {
	source, id = NormalizeIssueSource(source), NormalizeIssueID(id)
	if source == "" {
		return id
	}
	return source + ":" + id
}

func ParseIssueSpec(spec string) (RunIssue, error) {
	source, id, hasSource := strings.Cut(strings.TrimSpace(spec), ":")
	if !hasSource {
		return RunIssue{}, fmt.Errorf("%w: %q", ErrIssueSourceMissing, spec)
	}
	item := RunIssue{Source: source, ID: id}.Normalized()
	if item.Source == "" || !ValidIssueID(item.ID) {
		return RunIssue{}, fmt.Errorf("invalid issue %q", spec)
	}
	return item, nil
}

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

func (ri RunIssue) Spec() string {
	return IssueSpec(ri.Source, ri.ID)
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
	primary := RunIssue{Source: req.Source, ID: req.IssueID, Title: req.IssueTitle}
	return DeduplicateRunIssues(append([]RunIssue{primary}, req.Issues...))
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

func (r Run) IssueSpecs() []string {
	all := r.AllIssues()
	if len(all) == 0 {
		return nil
	}
	specs := make([]string, len(all))
	for i, it := range all {
		specs[i] = it.Spec()
	}
	return specs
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
