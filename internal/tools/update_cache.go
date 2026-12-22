package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const DefaultUpdateCheckTTL = 24 * time.Hour

type UpdateCache struct {
	CheckedAt     time.Time `json:"checked_at"`
	LatestVersion string    `json:"latest_version"`
	ReleaseURL    string    `json:"release_url,omitempty"`
}

func ReadUpdateCache(path string) (UpdateCache, bool) {
	if strings.TrimSpace(path) == "" {
		return UpdateCache{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return UpdateCache{}, false
	}
	var c UpdateCache
	if err := json.Unmarshal(data, &c); err != nil {
		return UpdateCache{}, false
	}
	if !IsValidReleaseTag(c.LatestVersion) {
		return UpdateCache{}, false
	}
	if c.ReleaseURL == "" {
		c.ReleaseURL = ReleaseURLPrefix + c.LatestVersion
	}
	return c, true
}

func WriteUpdateCache(path string, c UpdateCache) error {
	if strings.TrimSpace(path) == "" || !IsValidReleaseTag(c.LatestVersion) {
		return nil
	}
	if c.CheckedAt.IsZero() {
		c.CheckedAt = time.Now().UTC()
	}
	if c.ReleaseURL == "" {
		c.ReleaseURL = ReleaseURLPrefix + c.LatestVersion
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".update-check-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (m *Manager) CachedUpdateNotice(cachePath, currentVersion string, enabled bool) *UpdateNotice {
	if !enabled || IsDevVersion(currentVersion) {
		return nil
	}
	cache, ok := ReadUpdateCache(cachePath)
	if !ok {
		return nil
	}
	if !IsNewerVersion(currentVersion, cache.LatestVersion) {
		return nil
	}
	info := m.DetectInstall(currentVersion)
	return &UpdateNotice{
		CurrentVersion: strings.TrimSpace(currentVersion),
		LatestVersion:  cache.LatestVersion,
		ReleaseURL:     cache.ReleaseURL,
		UpdateAvail:    true,
		InstallMethod:  info.Method,
		CanSelfUpdate:  info.CanSelfUpdate,
		UpdateCommand:  info.UpdateCommand,
		CheckedAt:      cache.CheckedAt,
	}
}

func (m *Manager) CheckUpdateCached(ctx context.Context, cachePath, currentVersion string, ttl time.Duration, force bool) *UpdateNotice {
	if ttl <= 0 {
		ttl = DefaultUpdateCheckTTL
	}
	var (
		latest     string
		releaseURL string
		checkedAt  time.Time
	)
	if !force {
		if cache, ok := ReadUpdateCache(cachePath); ok && time.Since(cache.CheckedAt) < ttl {
			latest = cache.LatestVersion
			releaseURL = cache.ReleaseURL
			checkedAt = cache.CheckedAt
		}
	}
	if latest == "" {
		latest, releaseURL = m.FetchLatestRelease(ctx)
		if latest == "" {
			return nil
		}
		checkedAt = time.Now().UTC()
		if cachePath != "" {
			_ = WriteUpdateCache(cachePath, UpdateCache{
				CheckedAt:     checkedAt,
				LatestVersion: latest,
				ReleaseURL:    releaseURL,
			})
		}
	}
	info := m.DetectInstall(currentVersion)
	avail := IsNewerVersion(currentVersion, latest)
	return &UpdateNotice{
		CurrentVersion: strings.TrimSpace(currentVersion),
		LatestVersion:  latest,
		ReleaseURL:     releaseURL,
		UpdateAvail:    avail,
		InstallMethod:  info.Method,
		CanSelfUpdate:  info.CanSelfUpdate,
		UpdateCommand:  info.UpdateCommand,
		CheckedAt:      checkedAt,
	}
}

func IsUpdateCacheStale(path string, ttl time.Duration) bool {
	if ttl <= 0 {
		ttl = DefaultUpdateCheckTTL
	}
	cache, ok := ReadUpdateCache(path)
	if !ok {
		return true
	}
	return time.Since(cache.CheckedAt) >= ttl
}
