package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/prompt"
)

const maxMultiBranchPrimaryLen = 32

type resolvedDispatchIssue struct {
	issue model.RunIssue
	prov  issues.Provider
}

func (d *Daemon) resolveDispatchIssues(req *model.DispatchRequest) ([]resolvedDispatchIssue, error) {
	items := model.NormalizeDispatchIssues(*req)
	if len(items) == 0 {
		return nil, fmt.Errorf("issue_id is required (or new_issue with a title to create a dispatch issue)")
	}

	resolved := make([]resolvedDispatchIssue, 0, len(items))
	indexByKey := make(map[string]int, len(items))
	for _, item := range items {
		if !model.ValidIssueID(item.ID) {
			return nil, fmt.Errorf("invalid issue_id %q", issues.SanitizeLine(item.ID))
		}
		if item.Source == "" {
			return nil, fmt.Errorf("%w: %q", model.ErrIssueSourceMissing, item.ID)
		}
		prov, err := d.issues.Lookup(item.Source)
		if err != nil {
			return nil, err
		}
		if !prov.Available() {
			return nil, fmt.Errorf("%s issues are unavailable to the daemon: %s (fix it, then run 'dispatch daemon stop' so the next command restarts the daemon)", prov.DisplayName(), prov.StatusNote())
		}
		item.Source = prov.Name()
		item.ID = model.NormalizeIssueID(item.ID)
		key := item.Key()
		if idx, exists := indexByKey[key]; exists {
			if resolved[idx].issue.Title == "" && item.Title != "" {
				resolved[idx].issue.Title = item.Title
			}
			if resolved[idx].issue.URL == "" && item.URL != "" {
				resolved[idx].issue.URL = item.URL
			}
			continue
		}
		indexByKey[key] = len(resolved)
		resolved = append(resolved, resolvedDispatchIssue{issue: item, prov: prov})
	}

	req.Source = resolved[0].issue.Source
	req.IssueID = resolved[0].issue.ID
	req.IssueTitle = strings.TrimSpace(req.IssueTitle)
	if req.IssueTitle != "" && resolved[0].issue.Title == "" {
		resolved[0].issue.Title = req.IssueTitle
	}
	if req.IssueTitle == "" {
		req.IssueTitle = resolved[0].issue.Title
	}
	req.Issues = extractRunIssues(resolved)
	return resolved, nil
}

func extractRunIssues(resolved []resolvedDispatchIssue) []model.RunIssue {
	out := make([]model.RunIssue, len(resolved))
	for i, item := range resolved {
		out[i] = item.issue
	}
	return out
}

func (d *Daemon) fetchDispatchIssues(ctx context.Context, project model.Project, resolved []resolvedDispatchIssue, req *model.DispatchRequest) ([]model.RunIssue, []*model.IssueDetail) {
	runIssues := make([]model.RunIssue, 0, len(resolved))
	details := make([]*model.IssueDetail, 0, len(resolved))
	multi := len(resolved) > 1

	for i, item := range resolved {
		ri := item.issue
		detail, err := item.prov.Get(ctx, project, ri.ID)
		if err != nil {
			d.logger.Log(debuglog.Entry{
				Level:     "warn",
				Component: "dispatch",
				Action:    "issue.fetch",
				Error:     err.Error(),
				Details:   map[string]any{"source": item.prov.Name(), "issue_id": ri.ID, "project": project.Name},
			})
			if multi {
				detail = &model.IssueDetail{
					Issue: model.Issue{
						Source:  ri.Source,
						ID:      ri.ID,
						Title:   ri.Title,
						URL:     ri.URL,
						Project: project.Name,
					},
				}
			}
		} else if detail != nil {
			if strings.EqualFold(detail.ID, ri.ID) {
				ri.ID = detail.ID
			}
			if ri.Title == "" {
				ri.Title = strings.TrimSpace(detail.Title)
			}
			if ri.URL == "" {
				ri.URL = strings.TrimSpace(detail.URL)
			}
		}
		if i == 0 && strings.TrimSpace(req.IssueTitle) != "" {
			ri.Title = strings.TrimSpace(req.IssueTitle)
		}
		runIssues = append(runIssues, ri)
		if detail != nil {
			details = append(details, detail)
		}
	}

	runIssues = model.DeduplicateRunIssues(runIssues)
	if len(runIssues) > 0 {
		req.Source = runIssues[0].Source
		req.IssueID = runIssues[0].ID
		if strings.TrimSpace(req.IssueTitle) == "" {
			req.IssueTitle = runIssues[0].Title
		} else {
			runIssues[0].Title = strings.TrimSpace(req.IssueTitle)
		}
		req.Issues = runIssues
	}
	return runIssues, details
}

func (d *Daemon) writeRunPrompts(run model.Run, details []*model.IssueDetail) error {
	promptCfg := d.promptConfigForRun(run)
	sysContract := prompt.RenderSystemContract(promptCfg, run)
	taskPrompt := prompt.RenderTaskPromptMulti(run, details)
	promptText := prompt.RenderMulti(promptCfg, run, details)
	if err := os.WriteFile(filepath.Join(run.RunDir, "system_prompt.md"), []byte(sysContract), 0o644); err != nil {
		return fmt.Errorf("write system prompt: %w", err)
	}
	if err := os.WriteFile(filepath.Join(run.RunDir, "task_prompt.md"), []byte(taskPrompt), 0o644); err != nil {
		return fmt.Errorf("write task prompt: %w", err)
	}
	if _, err := d.store.WritePrompt(run, promptText); err != nil {
		return fmt.Errorf("write prompt: %w", err)
	}
	return nil
}

func (d *Daemon) ensureProvisionPrompts(ctx context.Context, project model.Project, run model.Run, localSysPath, localTaskPath, localPromptPath string) string {
	promptCfg := d.promptConfigForRun(run)
	contract := d.writeSystemPrompt(run, localSysPath)
	if _, statErr := os.Stat(localTaskPath); errors.Is(statErr, os.ErrNotExist) {
		if run.IsMultiIssue() {
			details := d.fetchRunIssueDetails(ctx, project, run)
			_ = os.WriteFile(localTaskPath, []byte(prompt.RenderTaskPromptMulti(run, details)), 0o644)
			if _, pErr := os.Stat(localPromptPath); errors.Is(pErr, os.ErrNotExist) {
				_, _ = d.store.WritePrompt(run, prompt.RenderMulti(promptCfg, run, details))
			}
			return localTaskPath
		}
		return localPromptPath
	}
	if task, err := os.ReadFile(localTaskPath); err == nil {
		_, _ = d.store.WritePrompt(run, strings.TrimSpace(contract)+"\n\n"+strings.TrimSpace(string(task))+"\n")
	}
	return localTaskPath
}

func (d *Daemon) writeSystemPrompt(run model.Run, path string) string {
	contract := prompt.RenderSystemContract(d.promptConfigForRun(run), run)
	_ = os.WriteFile(path, []byte(contract), 0o644)
	return contract
}

func (d *Daemon) fetchRunIssueDetails(ctx context.Context, project model.Project, run model.Run) []*model.IssueDetail {
	all := run.AllIssues()
	details := make([]*model.IssueDetail, 0, len(all))
	for _, ri := range all {
		fallback := &model.IssueDetail{
			Issue: model.Issue{
				Source:  ri.Source,
				ID:      ri.ID,
				Title:   ri.Title,
				URL:     ri.URL,
				Project: project.Name,
			},
		}
		prov, err := d.issues.Lookup(ri.Source)
		if err != nil || !prov.Available() {
			details = append(details, fallback)
			continue
		}
		detail, gerr := prov.Get(ctx, project, ri.ID)
		if gerr != nil || detail == nil {
			if gerr != nil {
				d.logger.LogRun(run.RunDir, debuglog.Entry{
					Level:     "warn",
					Component: "provision",
					RunID:     run.ID,
					Action:    "issue.fetch",
					Error:     gerr.Error(),
					Details:   map[string]any{"source": prov.Name(), "issue_id": ri.ID, "project": project.Name},
				})
			}
			details = append(details, fallback)
			continue
		}
		details = append(details, detail)
	}
	return details
}

func sameRunIssueSet(a, b []model.RunIssue) bool {
	if len(a) != len(b) {
		return false
	}
	keysA := make([]string, len(a))
	for i, it := range a {
		keysA[i] = it.Key()
	}
	keysB := make([]string, len(b))
	for i, it := range b {
		keysB[i] = it.Key()
	}
	sort.Strings(keysA)
	sort.Strings(keysB)
	for i := range keysA {
		if keysA[i] != keysB[i] {
			return false
		}
	}
	return true
}

func buildMultiBranchName(issueSlug string, extraCount int, suffix string) string {
	if len(issueSlug) > maxMultiBranchPrimaryLen {
		issueSlug = strings.Trim(issueSlug[:maxMultiBranchPrimaryLen], "-_")
		if issueSlug == "" {
			issueSlug = "issue"
		}
	}
	return fmt.Sprintf("dispatch/%s-plus-%d-%s", issueSlug, extraCount, suffix)
}

func buildMultiWindowName(run model.Run) string {
	primary := model.NormalizeIssueID(run.IssueID)
	if primary == "" {
		primary = "run"
	}
	return fmt.Sprintf("%s+%d-%s", primary, run.AdditionalIssueCount(), shortRunSuffix(run.ID))
}

func buildWindowName(run model.Run) string {
	name := baseWindowName(run)
	if run.Launches > 0 {
		return fmt.Sprintf("%s-%d", name, run.Launches+1)
	}
	return name
}

func baseWindowName(run model.Run) string {
	if run.IsMultiIssue() {
		return buildMultiWindowName(run)
	}
	issueSlug := sanitizeBranchToken(run.IssueID)
	if issueSlug == "" {
		issueSlug = "run"
	}
	if run.Harness != "" {
		issueSlug += "-" + run.Harness
	}
	return issueSlug + "-" + shortRunSuffix(run.ID)
}
