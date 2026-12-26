package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

func (m *Manager) FetchLatestRelease(ctx context.Context) (string, string) {
	if _, err := m.runner.LookPath("gh"); err == nil {
		out, _, err := m.runner.Run(ctx, "", "gh", "api", fmt.Sprintf("repos/%s/releases/latest", RepoSlug), "--jq", ".tag_name")
		if err == nil {
			tag := strings.TrimSpace(string(out))
			if IsValidReleaseTag(tag) {
				return tag, ReleaseURLPrefix + tag
			}
		}
	}
	out, _, err := m.runner.Run(ctx, "", "curl", "-fsSL", fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", RepoSlug))
	if err == nil {
		var payload struct {
			TagName string `json:"tag_name"`
			HTMLURL string `json:"html_url"`
		}
		if json.Unmarshal(out, &payload) == nil {
			tag := strings.TrimSpace(payload.TagName)
			if IsValidReleaseTag(tag) {
				url := strings.TrimSpace(payload.HTMLURL)
				if url == "" {
					url = ReleaseURLPrefix + tag
				}
				return tag, url
			}
		}
	}
	out, _, err = m.runner.Run(ctx, "", "curl", "-fsSI", "-o", "/dev/null", "-w", "%{redirect_url}", fmt.Sprintf("https://github.com/%s/releases/latest", RepoSlug))
	if err == nil {
		if tag := parseTagFromReleaseURL(string(out)); IsValidReleaseTag(tag) {
			return tag, ReleaseURLPrefix + tag
		}
	}
	return "", ""
}

func parseTagFromReleaseURL(rawURL string) string {
	u := strings.TrimSpace(rawURL)
	idx := strings.LastIndex(u, "/releases/tag/")
	if idx < 0 {
		return ""
	}
	tag := u[idx+len("/releases/tag/"):]
	if cut, _, ok := strings.Cut(tag, "?"); ok {
		tag = cut
	}
	if cut, _, ok := strings.Cut(tag, "#"); ok {
		tag = cut
	}
	return strings.Trim(tag, "/")
}
