package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/tools"
)

func (m *registerHostModal) pickRows() int {
	return len(m.candidates) + 1
}

func appendDetailField(body *[]string, st styles, width int, label string, val string, showEmpty bool) {
	val = strings.TrimSpace(val)
	if val == "" {
		if !showEmpty {
			return
		}
		val = "(none)"
	}
	prefix := fmt.Sprintf("%-*s", detailLabelWidth, label)
	valBudget := maxInt(10, width-detailLabelWidth-1)
	wrapped := wrapText(val, valBudget)
	for i, line := range wrapped {
		if i == 0 {
			*body = append(*body, st.detailLabel.Render(prefix)+" "+st.detailValue.Render(line))
		} else {
			*body = append(*body, strings.Repeat(" ", detailLabelWidth+1)+st.detailValue.Render(line))
		}
	}
}

type issueDetailView struct {
	project, source, sourceName, cacheKey string
	issue                                 model.Issue
	detail                                *model.IssueDetail
	loading                               bool
	errText                               string
	unavailableReason                     string
	scroll                                int
	overflow                              bool
}

func newIssueDetailView(project, source, sourceName, cacheKey string, issue model.Issue, detail *model.IssueDetail, loading bool) *issueDetailView {
	return &issueDetailView{
		project:    project,
		source:     source,
		sourceName: sourceName,
		cacheKey:   cacheKey,
		issue:      issue,
		detail:     detail,
		loading:    loading,
	}
}

func (m *issueDetailView) resolvedURL() string {
	if m.detail != nil && strings.TrimSpace(m.detail.URL) != "" {
		return strings.TrimSpace(m.detail.URL)
	}
	return strings.TrimSpace(m.issue.URL)
}

type projectInfoView struct {
	project    model.Project
	activeRuns int
	queuedRuns int
	totalRuns  int
	scroll     int
	overflow   bool
}

func newProjectInfoView(proj model.Project, runs []model.Run) *projectInfoView {
	v := &projectInfoView{project: proj}
	v.updateCounts(runs)
	return v
}

func (m *projectInfoView) updateCounts(runs []model.Run) {
	active, queued, total := 0, 0, 0
	for _, r := range runs {
		if r.Project != m.project.Name {
			continue
		}
		total++
		if r.Status.IsActive() {
			active++
		} else if r.Status == model.RunQueued {
			queued++
		}
	}
	m.activeRuns, m.queuedRuns, m.totalRuns = active, queued, total
}

func (m *projectInfoView) render(st styles, _ keyMap, innerWidth int, height int) []string {
	headerLines := []string{
		st.paneTitleAct.Render(truncateText("project · "+m.project.Name, innerWidth)),
		st.dividerMuted.Render(strings.Repeat("─", innerWidth)),
	}

	body := make([]string, 0, 20)
	appendDetailField(&body, st, innerWidth, "Name", m.project.Name, true)
	appendDetailField(&body, st, innerWidth, "Local Path", shortenHome(m.project.LocalPath), true)
	appendDetailField(&body, st, innerWidth, "Repo Slug", m.project.RepoSlug(), true)
	appendDetailField(&body, st, innerWidth, "Git Host", m.project.GitHost, true)
	appendDetailField(&body, st, innerWidth, "Remote URL", m.project.RemoteURL, true)
	if sources := projectSourcesLabel(m.project); sources != "" {
		appendDetailField(&body, st, innerWidth, "Sources", sources, false)
	}
	appendDetailField(&body, st, innerWidth, "Runs", fmt.Sprintf("%d active · %d queued · %d total", m.activeRuns, m.queuedRuns, m.totalRuns), true)

	body = append(body, "", st.dividerMuted.Render(strings.Repeat("─", innerWidth)), st.sectionLabel.Render("remote host paths"))
	if len(m.project.HostPaths) == 0 {
		body = append(body, st.rowMuted.Render("No remote host paths configured."))
	} else {
		aliases := make([]string, 0, len(m.project.HostPaths))
		for k := range m.project.HostPaths {
			aliases = append(aliases, k)
		}
		sort.Strings(aliases)
		for _, alias := range aliases {
			appendDetailField(&body, st, innerWidth, alias, m.project.HostPaths[alias], true)
		}
	}

	m.overflow = len(body) > maxInt(1, height-len(headerLines))
	return layoutDetailPane(st, innerWidth, height, headerLines, body, &m.scroll)
}

func expandTilde(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func shortenHome(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	prefix := home + string(filepath.Separator)
	if strings.HasPrefix(p, prefix) {
		return "~/" + strings.TrimPrefix(p, prefix)
	}
	return p
}

func isExistingDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func newOnboardingModal(cfg *config.Config, toolMgr *tools.Manager, harnessReg *harness.Registry) *onboardingModal {
	m := &onboardingModal{
		cfg:        cfg,
		toolMgr:    toolMgr,
		harnessReg: harnessReg,
		step:       onboardStepTools,
	}
	m.reloadTools()
	m.reloadHarnesses("")
	return m
}

func (m *onboardingModal) markCompleted() {
	if m.cfg != nil {
		_ = m.cfg.Update(func(c *config.Config) { c.OnboardingCompleted = true })
	}
}
