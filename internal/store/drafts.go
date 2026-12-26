package store

import (
	"strings"
	"time"
)

type IssueDraftRecord struct {
	Title     string            `json:"title,omitempty"`
	Body      string            `json:"body,omitempty"`
	Fields    map[string]string `json:"fields,omitempty"`
	UpdatedAt time.Time         `json:"updated_at,omitempty"`
}

func draftKey(project, source string) string {
	return strings.TrimSpace(project) + "|" + strings.ToLower(strings.TrimSpace(source))
}

func (r IssueDraftRecord) empty() bool {
	if strings.TrimSpace(r.Title) != "" || strings.TrimSpace(r.Body) != "" {
		return false
	}
	for _, v := range r.Fields {
		if strings.TrimSpace(v) != "" {
			return false
		}
	}
	return true
}

func (s *Store) SaveIssueDraft(project, source string, draft IssueDraftRecord) error {
	if s == nil {
		return nil
	}
	project = strings.TrimSpace(project)
	source = strings.TrimSpace(source)
	if project == "" || source == "" {
		return nil
	}
	return s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		if st.Drafts == nil {
			st.Drafts = map[string]IssueDraftRecord{}
		}
		key := draftKey(project, source)
		if draft.empty() {
			delete(st.Drafts, key)
			return s.writeStateLocked(st)
		}
		draft.UpdatedAt = time.Now().UTC()
		st.Drafts[key] = draft
		return s.writeStateLocked(st)
	})
}

func (s *Store) LoadIssueDraft(project, source string) (IssueDraftRecord, bool, error) {
	if s == nil {
		return IssueDraftRecord{}, false, nil
	}
	project = strings.TrimSpace(project)
	source = strings.TrimSpace(source)
	if project == "" || source == "" {
		return IssueDraftRecord{}, false, nil
	}
	var out IssueDraftRecord
	var ok bool
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		out, ok = st.Drafts[draftKey(project, source)]
		return nil
	})
	if err != nil {
		return IssueDraftRecord{}, false, err
	}
	if !ok || out.empty() {
		return IssueDraftRecord{}, false, nil
	}
	return out, true, nil
}

func (s *Store) DeleteIssueDraft(project, source string) error {
	if s == nil {
		return nil
	}
	project = strings.TrimSpace(project)
	source = strings.TrimSpace(source)
	if project == "" || source == "" {
		return nil
	}
	return s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		if st.Drafts == nil {
			return nil
		}
		key := draftKey(project, source)
		if _, ok := st.Drafts[key]; !ok {
			return nil
		}
		delete(st.Drafts, key)
		return s.writeStateLocked(st)
	})
}
