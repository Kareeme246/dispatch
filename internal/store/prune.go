package store

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

type OrphanDir struct {
	Path    string
	Project string
	RunID   string
	Bytes   int64
	ModTime time.Time
}

func (s *Store) RunsDir() string {
	return s.runsDir
}

func (s *Store) DeleteRuns(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	drop := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		trimmed := strings.TrimSpace(id)
		if trimmed != "" {
			drop[trimmed] = struct{}{}
		}
	}
	if len(drop) == 0 {
		return nil
	}
	return s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		changed := false
		now := time.Now().UTC()
		for id := range drop {
			run, ok := st.Runs[id]
			if !ok {
				continue
			}
			if run.Owner != "" {
				return ErrNotOwner
			}
			if err := s.removeManifest(run); err != nil {
				return err
			}
			delete(st.Runs, id)
			st.markGone(id, run.MasterID, GonePruned, now)
			changed = true
		}
		for artID, art := range st.Artifacts {
			if _, ok := drop[art.RunID]; ok {
				delete(st.Artifacts, artID)
				changed = true
			}
		}
		if !changed {
			return nil
		}
		return s.writeStateLocked(st)
	})
}

func (s *Store) removeManifest(r model.Run) error {
	if r.RunDir == "" {
		return nil
	}
	err := os.Remove(filepath.Join(r.RunDir, "manifest.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Store) RemoveRunDir(runDir string) (int64, error) {
	cleanDir := filepath.Clean(strings.TrimSpace(runDir))
	if cleanDir == "" || !IsStrictSubpath(s.runsDir, cleanDir) {
		return 0, nil
	}
	if _, err := os.Stat(cleanDir); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	bytes := DirSize(cleanDir)
	if err := os.RemoveAll(cleanDir); err != nil {
		return 0, err
	}
	parent := filepath.Dir(cleanDir)
	if IsStrictSubpath(s.runsDir, parent) {
		_ = os.Remove(parent)
	}
	return bytes, nil
}

func (s *Store) ListOrphanRunDirs(project string, minAge time.Duration, now time.Time) ([]OrphanDir, error) {
	if strings.TrimSpace(s.runsDir) == "" {
		return nil, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	knownIDs := make(map[string]struct{})
	knownDirs := make(map[string]struct{})
	if err := s.withLock(func() error {
		st, err := s.readStateLocked()
		if err != nil {
			return err
		}
		for id, r := range st.Runs {
			knownIDs[id] = struct{}{}
			if strings.TrimSpace(r.RunDir) != "" {
				knownDirs[filepath.Clean(r.RunDir)] = struct{}{}
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	filterSlug := ""
	if strings.TrimSpace(project) != "" {
		filterSlug = sanitizeSlug(project)
	}

	projEntries, err := os.ReadDir(s.runsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	out := make([]OrphanDir, 0)
	for _, pe := range projEntries {
		if !pe.IsDir() {
			continue
		}
		projSlug := pe.Name()
		if filterSlug != "" && projSlug != filterSlug {
			continue
		}
		projDir := filepath.Join(s.runsDir, projSlug)
		runEntries, rerr := os.ReadDir(projDir)
		if rerr != nil {
			continue
		}
		for _, re := range runEntries {
			if !re.IsDir() {
				continue
			}
			runID := re.Name()
			fullPath := filepath.Clean(filepath.Join(projDir, runID))
			if !IsStrictSubpath(s.runsDir, fullPath) {
				continue
			}
			if _, ok := knownIDs[runID]; ok {
				continue
			}
			if _, ok := knownDirs[fullPath]; ok {
				continue
			}
			info, ierr := re.Info()
			modTime := time.Time{}
			if ierr == nil && info != nil {
				modTime = info.ModTime().UTC()
			}
			if minAge > 0 && !modTime.IsZero() && now.Sub(modTime) < minAge {
				continue
			}
			out = append(out, OrphanDir{
				Path:    fullPath,
				Project: projSlug,
				RunID:   runID,
				Bytes:   DirSize(fullPath),
				ModTime: modTime,
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out, nil
}

func DirSize(root string) int64 {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		return 0
	}
	info, err := os.Lstat(trimmed)
	if err != nil {
		return 0
	}
	if !info.IsDir() {
		if info.Mode().IsRegular() {
			return info.Size()
		}
		return 0
	}
	return dirSizeRecursive(trimmed)
}

func dirSizeRecursive(dir string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, entry := range entries {
		if entry.IsDir() {
			total += dirSizeRecursive(filepath.Join(dir, entry.Name()))
			continue
		}
		info, ierr := entry.Info()
		if ierr == nil && info != nil && info.Mode().IsRegular() {
			total += info.Size()
		}
	}
	return total
}

func IsStrictSubpath(base, target string) bool {
	cleanBase := filepath.Clean(strings.TrimSpace(base))
	cleanTarget := filepath.Clean(strings.TrimSpace(target))
	if cleanBase == "" || cleanTarget == "" || cleanBase == "." || cleanTarget == "." {
		return false
	}
	rel, err := filepath.Rel(cleanBase, cleanTarget)
	if err != nil || rel == "." || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func SanitizeSlug(s string) string {
	return sanitizeSlug(s)
}
