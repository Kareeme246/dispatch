package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

var ErrNotFound = errors.New("not found")

type persistedState struct {
	Version   int                                       `json:"version"`
	Projects  map[string]model.Project                  `json:"projects"`
	Runs      map[string]model.Run                      `json:"runs"`
	Artifacts map[string]model.Artifact                 `json:"artifacts"`
	Issues    map[string]map[string]model.InternalIssue `json:"issues,omitempty"`
	IssueSeq  map[string]int                            `json:"issue_seq,omitempty"`
	Drafts    map[string]IssueDraftRecord               `json:"issue_drafts,omitempty"`
}

type Store struct {
	mu        sync.Mutex
	statePath string
	lockPath  string
	runsDir   string
}

func Open(statePath string, runsDir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(runsDir, 0o755); err != nil {
		return nil, err
	}
	s := &Store{
		statePath: statePath,
		lockPath:  statePath + ".lock",
		runsDir:   runsDir,
	}
	err := s.withLock(func() error {
		_, statErr := os.Stat(s.statePath)
		if errors.Is(statErr, os.ErrNotExist) {
			st := newEmptyState()
			s.rebuildFromRunsDir(st)
			return s.writeStateLocked(st)
		}
		return statErr
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return nil
}

func newEmptyState() *persistedState {
	return &persistedState{
		Version:   1,
		Projects:  map[string]model.Project{},
		Runs:      map[string]model.Run{},
		Artifacts: map[string]model.Artifact{},
		Issues:    map[string]map[string]model.InternalIssue{},
		IssueSeq:  map[string]int{},
		Drafts:    map[string]IssueDraftRecord{},
	}
}

func (s *Store) withLock(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.OpenFile(s.lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	}()
	return fn()
}

func (s *Store) readStateLocked() (*persistedState, error) {
	data, err := os.ReadFile(s.statePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			st := newEmptyState()
			s.rebuildFromRunsDir(st)
			return st, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return newEmptyState(), nil
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("parse state json %s: %w", s.statePath, err)
	}
	if st.Projects == nil {
		st.Projects = map[string]model.Project{}
	}
	for name, p := range st.Projects {
		st.Projects[name] = p.Normalized()
	}
	if st.Runs == nil {
		st.Runs = map[string]model.Run{}
	}
	if st.Artifacts == nil {
		st.Artifacts = map[string]model.Artifact{}
	}
	if st.Issues == nil {
		st.Issues = map[string]map[string]model.InternalIssue{}
	}
	if st.IssueSeq == nil {
		st.IssueSeq = map[string]int{}
	}
	if st.Drafts == nil {
		st.Drafts = map[string]IssueDraftRecord{}
	}
	if st.Version == 0 {
		st.Version = 1
	}
	return &st, nil
}

func (s *Store) writeStateLocked(st *persistedState) error {
	if st.Version == 0 {
		st.Version = 1
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmpPath := fmt.Sprintf("%s.tmp.%d", s.statePath, time.Now().UnixNano())
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, s.statePath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (s *Store) rebuildFromRunsDir(st *persistedState) {
	_ = filepath.WalkDir(s.runsDir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "manifest.json" {
			if raw, readErr := os.ReadFile(path); readErr == nil {
				var r model.Run
				if json.Unmarshal(raw, &r) == nil && r.ID != "" {
					st.Runs[r.ID] = r
				}
			}
		}
		return nil
	})
}

func (s *Store) UpsertProject(p model.Project) (model.Project, error) {
	now := time.Now().UTC()
	var saved model.Project
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		if existing, ok := st.Projects[p.Name]; ok && !existing.CreatedAt.IsZero() && p.CreatedAt.IsZero() {
			p.CreatedAt = existing.CreatedAt
		}
		if p.CreatedAt.IsZero() {
			p.CreatedAt = now
		}
		p.UpdatedAt = now
		p = p.Normalized()
		if p.HostPaths == nil {
			p.HostPaths = map[string]string{}
		}
		st.Projects[p.Name] = p
		saved = p
		return s.writeStateLocked(st)
	})
	return saved, err
}

func (s *Store) ListProjects() ([]model.Project, error) {
	var out []model.Project
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		out = make([]model.Project, 0, len(st.Projects))
		for _, p := range st.Projects {
			if p.HostPaths == nil {
				p.HostPaths = map[string]string{}
			}
			out = append(out, p)
		}
		sort.Slice(out, func(i, j int) bool {
			return out[i].Name < out[j].Name
		})
		return nil
	})
	return out, err
}

func (s *Store) GetProject(name string) (model.Project, error) {
	var found model.Project
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		p, ok := st.Projects[name]
		if !ok {
			return ErrNotFound
		}
		if p.HostPaths == nil {
			p.HostPaths = map[string]string{}
		}
		found = p
		return nil
	})
	return found, err
}

func (s *Store) DeleteProject(name string) error {
	return s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		if _, ok := st.Projects[name]; !ok {
			return ErrNotFound
		}
		delete(st.Projects, name)
		return s.writeStateLocked(st)
	})
}

func (s *Store) CreateRun(r model.Run) (model.Run, error) {
	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	if r.RunDir == "" {
		r.RunDir = filepath.Join(s.runsDir, sanitizeSlug(r.Project), r.ID)
	}
	if r.ArtifactDir == "" {
		r.ArtifactDir = filepath.Join(r.RunDir, "artifacts")
	}
	if err := os.MkdirAll(r.ArtifactDir, 0o755); err != nil {
		return r, err
	}
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		if _, exists := st.Runs[r.ID]; exists {
			return fmt.Errorf("run %q already exists", r.ID)
		}
		st.Runs[r.ID] = r
		if err := s.writeStateLocked(st); err != nil {
			return err
		}
		return s.WriteManifest(r)
	})
	return r, err
}

func (s *Store) UpdateRun(r model.Run) (model.Run, error) {
	r.UpdatedAt = time.Now().UTC()
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		if _, ok := st.Runs[r.ID]; !ok {
			return ErrNotFound
		}
		st.Runs[r.ID] = r
		if err := s.writeStateLocked(st); err != nil {
			return err
		}
		if r.RunDir != "" {
			_ = s.WriteManifest(r)
		}
		return nil
	})
	return r, err
}

func (s *Store) GetRun(id string) (model.Run, error) {
	var found model.Run
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		r, ok := st.Runs[id]
		if !ok {
			return ErrNotFound
		}
		found = r
		return nil
	})
	return found, err
}

type RunFilter struct {
	Project string
	Status  model.RunStatus
	Limit   int
}

func (s *Store) ListRuns(filter RunFilter) ([]model.Run, error) {
	var out []model.Run
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		out = make([]model.Run, 0, len(st.Runs))
		for _, r := range st.Runs {
			if filter.Project != "" && r.Project != filter.Project {
				continue
			}
			if filter.Status != "" && r.Status != filter.Status {
				continue
			}
			out = append(out, r)
		}
		if filter.Status == model.RunQueued {
			sort.Slice(out, func(i, j int) bool {
				ri, rj := out[i].Priority.Rank(), out[j].Priority.Rank()
				if ri != rj {
					return ri < rj
				}
				if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
					return out[i].CreatedAt.Before(out[j].CreatedAt)
				}
				return out[i].ID < out[j].ID
			})
		} else {
			sort.Slice(out, func(i, j int) bool {
				if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
					return out[i].CreatedAt.After(out[j].CreatedAt)
				}
				return out[i].ID > out[j].ID
			})
		}
		if filter.Limit > 0 && len(out) > filter.Limit {
			out = out[:filter.Limit]
		}
		return nil
	})
	return out, err
}

func (s *Store) ListQueuedRuns() ([]model.Run, error) {
	return s.ListRuns(RunFilter{Status: model.RunQueued})
}

func (s *Store) ListActiveRuns() ([]model.Run, error) {
	var out []model.Run
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		out = make([]model.Run, 0)
		for _, r := range st.Runs {
			if r.Status.IsActive() {
				out = append(out, r)
			}
		}
		sort.Slice(out, func(i, j int) bool {
			if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
				return out[i].CreatedAt.After(out[j].CreatedAt)
			}
			return out[i].ID > out[j].ID
		})
		return nil
	})
	return out, err
}

func (s *Store) WriteManifest(r model.Run) error {
	if r.RunDir == "" {
		return nil
	}
	if err := os.MkdirAll(r.RunDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	p := filepath.Join(r.RunDir, "manifest.json")
	tmp := fmt.Sprintf("%s.tmp.%d", p, time.Now().UnixNano())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (s *Store) WritePrompt(r model.Run, promptText string) (string, error) {
	if err := os.MkdirAll(r.RunDir, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(r.RunDir, "prompt.md")
	if err := os.WriteFile(p, []byte(promptText), 0o644); err != nil {
		return "", err
	}
	return p, nil
}

func (s *Store) AppendEvent(runDir string, ev model.RunEvent) (retErr error) {
	if runDir == "" {
		return nil
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(runDir, "events.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && retErr == nil {
			retErr = cerr
		}
	}()
	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return err
}

func (s *Store) ReadEvents(runDir string) ([]model.RunEvent, error) {
	f, err := os.Open(filepath.Join(runDir, "events.jsonl"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()
	out := make([]model.RunEvent, 0)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev model.RunEvent
		if err := json.Unmarshal([]byte(line), &ev); err == nil {
			out = append(out, ev)
		}
	}
	return out, sc.Err()
}

func (s *Store) UpsertArtifact(a model.Artifact) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	return s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		st.Artifacts[a.ID] = a
		return s.writeStateLocked(st)
	})
}

func (s *Store) ListArtifacts(project string, runID string) ([]model.Artifact, error) {
	var out []model.Artifact
	err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		out = make([]model.Artifact, 0, len(st.Artifacts))
		for _, a := range st.Artifacts {
			if project != "" && a.Project != project {
				continue
			}
			if runID != "" && a.RunID != runID {
				continue
			}
			out = append(out, a)
		}
		sort.Slice(out, func(i, j int) bool {
			if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
				return out[i].CreatedAt.After(out[j].CreatedAt)
			}
			return out[i].ID > out[j].ID
		})
		return nil
	})
	return out, err
}

func (s *Store) SyncRunArtifacts(r model.Run) ([]model.Artifact, error) {
	if r.ArtifactDir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(r.ArtifactDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	found := make([]model.Artifact, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		fullPath := filepath.Join(r.ArtifactDir, entry.Name())
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		kind := "file"
		switch ext {
		case ".html", ".htm":
			kind = "lavish-html"
		case ".md":
			kind = "markdown"
		case ".json":
			kind = "json"
		}
		info, _ := entry.Info()
		created := time.Now().UTC()
		if info != nil {
			created = info.ModTime().UTC()
		}
		art := model.Artifact{
			ID:        fmt.Sprintf("%s:%s", r.ID, entry.Name()),
			RunID:     r.ID,
			Project:   r.Project,
			Kind:      kind,
			Path:      fullPath,
			Title:     entry.Name(),
			CreatedAt: created,
		}
		if err := s.UpsertArtifact(art); err != nil {
			return nil, err
		}
		found = append(found, art)
	}
	return found, nil
}

func sanitizeSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "project"
	}
	return out
}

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
