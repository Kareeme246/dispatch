package delivery

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type PRChecks struct {
	State            string
	MergeStateStatus string
	Total            int
	Passed           int
	Pending          int
	Failed           int
	FailedNames      []string
}

func (p PRChecks) Summary() string {
	if p.Total == 0 {
		if p.MergeStateStatus != "" {
			return "no checks (" + strings.ToLower(p.MergeStateStatus) + ")"
		}
		return "no checks reported yet"
	}
	parts := make([]string, 0, 3)
	if p.Passed > 0 {
		parts = append(parts, fmt.Sprintf("%d passed", p.Passed))
	}
	if p.Pending > 0 {
		parts = append(parts, fmt.Sprintf("%d pending", p.Pending))
	}
	if p.Failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", p.Failed))
	}
	return strings.Join(parts, ", ")
}

func EvaluateOpenPR(prNumber int, checks PRChecks) (merged bool, waiting bool, reason string) {
	switch {
	case checks.State == PRMerged:
		return true, false, fmt.Sprintf("PR #%d merged", prNumber)
	case checks.State == PRClosed:
		return false, false, fmt.Sprintf("PR #%d was closed without merging", prNumber)
	case checks.Failed > 0:
		return false, false, fmt.Sprintf("PR #%d has failing CI checks: %s", prNumber, strings.Join(checks.FailedNames, ", "))
	case checks.MergeStateStatus == "DIRTY":
		return false, false, fmt.Sprintf("PR #%d has merge conflicts", prNumber)
	case checks.Pending > 0:
		return false, true, fmt.Sprintf("PR #%d is open; CI checks still running (%s)", prNumber, checks.Summary())
	case checks.Total == 0:
		return false, true, fmt.Sprintf("PR #%d is open; no checks reported yet", prNumber)
	default:
		return false, true, fmt.Sprintf("PR #%d checks passed; waiting for it to merge (%s)", prNumber, strings.ToLower(checks.MergeStateStatus))
	}
}

type prChecksRecord struct {
	State             string          `json:"state"`
	MergeStateStatus  string          `json:"mergeStateStatus"`
	StatusCheckRollup []rollupElement `json:"statusCheckRollup"`
}

type rollupElement struct {
	Name       string `json:"name"`
	Context    string `json:"context"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	State      string `json:"state"`
}

func (c *Checker) InspectPRChecks(ctx context.Context, repo string, prNumber int) (PRChecks, error) {
	if prNumber <= 0 {
		return PRChecks{}, ErrUnsupported
	}
	out, err := c.gh(ctx, withRepo([]string{"pr", "view", strconv.Itoa(prNumber)}, repo, "--json", "state,mergeStateStatus,statusCheckRollup")...)
	if err != nil {
		return PRChecks{}, err
	}
	return ParsePRChecks(out)
}

func ParsePRChecks(data []byte) (PRChecks, error) {
	var rec prChecksRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return PRChecks{}, fmt.Errorf("parse gh pr view: %w", err)
	}
	return classifyPRChecks(rec), nil
}

func classifyPRChecks(rec prChecksRecord) PRChecks {
	res := PRChecks{
		State:            strings.ToLower(strings.TrimSpace(rec.State)),
		MergeStateStatus: strings.ToUpper(strings.TrimSpace(rec.MergeStateStatus)),
		Total:            len(rec.StatusCheckRollup),
	}
	for _, item := range rec.StatusCheckRollup {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = strings.TrimSpace(item.Context)
		}
		if name == "" {
			name = "check"
		}
		switch classifyRollupItem(item) {
		case "passed":
			res.Passed++
		case "failed":
			res.Failed++
			res.FailedNames = append(res.FailedNames, name)
		default:
			res.Pending++
		}
	}
	return res
}

func classifyRollupItem(item rollupElement) string {
	status := strings.ToUpper(strings.TrimSpace(item.Status))
	conclusion := strings.ToUpper(strings.TrimSpace(item.Conclusion))
	state := strings.ToUpper(strings.TrimSpace(item.State))

	if status != "" {
		if status != "COMPLETED" {
			return "pending"
		}
		switch conclusion {
		case "SUCCESS", "NEUTRAL", "SKIPPED":
			return "passed"
		case "":
			return "pending"
		default:
			return "failed"
		}
	}

	switch state {
	case "SUCCESS":
		return "passed"
	case "FAILURE", "ERROR":
		return "failed"
	default:
		return "pending"
	}
}
