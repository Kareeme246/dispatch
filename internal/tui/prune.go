package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/daemon"
	"github.com/Kareeme246/dispatch/internal/ipc"
)

type pruneResultMsg struct {
	seq   int
	apply bool
	res   ipc.PruneResult
	err   error
}

type pruneModal struct {
	loading       bool
	applying      bool
	allAges       bool
	includeParked bool
	force         bool
	saveProgress  bool
	pruneOrphans  bool
	seq           int
	preview       *ipc.PruneResult
	errMsg        string
	statusMsg     string
	cancel        context.CancelFunc
}

func newPruneModal() *pruneModal {
	return &pruneModal{
		loading: true,
		seq:     1,
	}
}

func (p *pruneModal) params(apply bool) ipc.PruneParams {
	olderThan := "7d"
	if p.allAges {
		olderThan = ""
	}
	return ipc.PruneParams{
		Apply:         apply,
		OlderThan:     olderThan,
		All:           p.allAges,
		IncludeParked: p.includeParked,
		Force:         p.force,
		SaveProgress:  p.saveProgress,
		PruneOrphans:  p.pruneOrphans,
	}
}

func (p *pruneModal) canExecute() bool {
	if p.loading || p.applying || p.preview == nil {
		return false
	}
	res := p.preview
	if len(res.Runs) > 0 || len(res.OrphanDirs) > 0 || res.DaemonLog.ReclaimedBytes > 0 {
		return true
	}
	for _, pool := range res.Pools {
		if pool.Candidates > 0 {
			return true
		}
	}
	return false
}

func (m *Model) openPruneModal() tea.Cmd {
	m.pruneModal = newPruneModal()
	return m.runPruneCmd(m.pruneModal.seq, m.pruneModal.params(false))
}

func (m *Model) runPruneCmd(seq int, params ipc.PruneParams) tea.Cmd {
	api := m.daemon
	cfg := m.cfg
	st := m.store
	runner := m.runner
	ctx := context.Background()
	if m.pruneModal != nil {
		if m.pruneModal.cancel != nil {
			m.pruneModal.cancel()
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), requestTimeoutQuick)
		m.pruneModal.cancel = cancel
	}
	return func() tea.Msg {
		var (
			res ipc.PruneResult
			err error
		)
		switch {
		case api != nil:
			res, err = api.Prune(ctx, params)
		case cfg != nil && st != nil:
			d := daemon.New(cfg, st, runner)
			res, err = d.Prune(ctx, params)
		default:
			err = fmt.Errorf("storage prune unavailable")
		}
		return pruneResultMsg{
			seq:   seq,
			apply: params.Apply,
			res:   res,
			err:   err,
		}
	}
}

func (m *Model) updatePruneModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	pm := m.pruneModal
	if pm == nil {
		return m, nil
	}
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	if pm.applying {
		if km.String() == "esc" {
			if pm.cancel != nil {
				pm.cancel()
				pm.cancel = nil
			}
			pm.seq++
			pm.applying = false
			pm.loading = false
			pm.errMsg = ""
			pm.statusMsg = "Prune canceled"
		}
		return m, nil
	}
	switch km.String() {
	case "esc", "q":
		if pm.cancel != nil {
			pm.cancel()
			pm.cancel = nil
		}
		m.pruneModal = nil
		return m, nil
	case "a":
		pm.allAges = !pm.allAges
		return m, m.refreshPrunePreview(pm)
	case "p":
		pm.includeParked = !pm.includeParked
		return m, m.refreshPrunePreview(pm)
	case "f":
		pm.force = !pm.force
		if pm.force {
			pm.saveProgress = false
		}
		return m, m.refreshPrunePreview(pm)
	case "s":
		pm.saveProgress = !pm.saveProgress
		if pm.saveProgress {
			pm.force = false
		}
		return m, m.refreshPrunePreview(pm)
	case "o":
		pm.pruneOrphans = !pm.pruneOrphans
		return m, m.refreshPrunePreview(pm)
	case "r":
		return m, m.refreshPrunePreview(pm)
	case "enter", "y":
		if !pm.canExecute() {
			return m, nil
		}
		pm.applying = true
		pm.errMsg = ""
		pm.statusMsg = ""
		pm.seq++
		return m, m.runPruneCmd(pm.seq, pm.params(true))
	default:
		return m, nil
	}
}

func (m *Model) refreshPrunePreview(pm *pruneModal) tea.Cmd {
	pm.loading = true
	pm.errMsg = ""
	pm.statusMsg = ""
	pm.seq++
	return m.runPruneCmd(pm.seq, pm.params(false))
}

func (m *Model) handlePruneResultMsg(msg pruneResultMsg) (tea.Model, tea.Cmd) {
	pm := m.pruneModal
	if pm == nil || msg.seq != pm.seq {
		return m, nil
	}
	if pm.cancel != nil {
		pm.cancel()
		pm.cancel = nil
	}
	if msg.err != nil {
		pm.loading = false
		pm.applying = false
		pm.errMsg = msg.err.Error()
		if msg.apply {
			m.setToast(fmt.Sprintf("Prune failed: %v", msg.err), true)
		}
		return m, nil
	}
	if !msg.apply {
		resCopy := msg.res
		pm.preview = &resCopy
		pm.loading = false
		pm.errMsg = ""
		return m, nil
	}
	m.pruneModal = nil
	m.setToast(formatPruneToast(msg.res), false)
	return m, m.fetchSnapshotCmd()
}

func formatPruneToast(res ipc.PruneResult) string {
	returned := 0
	saved := 0
	for _, r := range res.Runs {
		if r.WorktreeReturned {
			returned++
		}
		if r.SavedBranch != "" {
			saved++
		}
	}
	pools := 0
	for _, p := range res.Pools {
		pools += p.Removed
	}
	parts := make([]string, 0, 5)
	if len(res.Runs) > 0 {
		parts = append(parts, fmt.Sprintf("%d run(s)", len(res.Runs)))
	}
	if returned > 0 {
		parts = append(parts, fmt.Sprintf("%d worktree(s)", returned))
	}
	if saved > 0 {
		parts = append(parts, fmt.Sprintf("%d saved branch(es)", saved))
	}
	if pools > 0 {
		parts = append(parts, fmt.Sprintf("%d pool slot(s)", pools))
	}
	if res.ReclaimedBytes > 0 {
		parts = append(parts, formatHumanBytes(res.ReclaimedBytes)+" local")
	}
	if len(parts) == 0 {
		return "Prune completed (nothing to remove)"
	}
	return "Pruned " + strings.Join(parts, ", ")
}

func (p *pruneModal) view(st styles, maxWidth int, maxHeight int, spinnerFrame string) string {
	boxWidth, innerWidth := resolveOverlayWidths(overlayWidthStandard, maxWidth)
	ageLabel := "older than 7d"
	if p.allAges {
		ageLabel = "all ages"
	}
	subtitle := "dry-run preview · " + ageLabel

	toggleLine := func(key, label string, on bool) string {
		state := "[ ]"
		if on {
			state = "[x]"
		}
		return st.overlayLine.Render(" ") + st.overlayAuto.Render(key+" ") + st.overlayMuted.Render(state+" ") + st.overlayLine.Render(label)
	}

	var body []string
	if !p.applying {
		body = append(body,
			toggleLine("a", "All terminal runs (ignore 7d age threshold)", p.allAges),
			toggleLine("p", "Include old parked runs", p.includeParked),
			toggleLine("s", "Save dirty/unpushed worktrees to dispatch/saved/... branches", p.saveProgress),
			toggleLine("f", "Force-return dirty or unpushed worktrees", p.force),
			toggleLine("o", "Include treehouse backing-repo-missing orphans", p.pruneOrphans),
			"",
		)
	}
	if p.statusMsg != "" {
		body = append(body, st.overlayDone.Render(" "+truncateText(p.statusMsg, innerWidth-2)), "")
	}

	switch {
	case p.applying:
		body = append(body, st.overlayAuto.Render(" "+spinnerFrame+" Pruning old runs, worktrees, pools, and logs..."))
	case p.loading:
		body = append(body, st.overlayMuted.Render(" "+spinnerFrame+" Scanning runs, retained worktrees, pools, and daemon.log..."))
	case p.errMsg != "":
		body = append(body, st.overlayErr.Render(" "+truncateText("Error: "+p.errMsg, innerWidth-1)))
	case p.preview != nil:
		res := p.preview
		returned := 0
		saved := 0
		for _, r := range res.Runs {
			if r.WorktreeReturned {
				returned++
			}
			if r.SavedBranch != "" {
				saved++
			}
		}
		runSummary := fmt.Sprintf("Runs to remove: %d  (retained worktrees to return: %d)", len(res.Runs), returned)
		if saved > 0 {
			runSummary += fmt.Sprintf("  (save to branch: %d)", saved)
		}
		body = append(body,
			st.overlayLine.Render(" "+truncateText(runSummary, innerWidth-1)),
			st.overlayLine.Render(" "+truncateText(fmt.Sprintf("Orphan run dirs: %d  ·  daemon.log reclaim: %s", len(res.OrphanDirs), formatHumanBytes(res.DaemonLog.ReclaimedBytes)), innerWidth-1)),
			st.overlayDone.Render(" "+truncateText("Estimated local reclaim: "+formatHumanBytes(res.ReclaimedBytes), innerWidth-1)),
		)
		if len(res.Pools) > 0 {
			body = append(body, "")
			for _, pool := range res.Pools {
				line := fmt.Sprintf("Pool %-10s ", pool.Host)
				switch {
				case !pool.Reachable:
					line += "offline (" + pool.Error + ")"
					body = append(body, st.overlayWarn.Render(" "+truncateText(line, innerWidth-1)))
				case pool.Error != "":
					line += "error: " + pool.Error
					body = append(body, st.overlayErr.Render(" "+truncateText(line, innerWidth-1)))
				default:
					line += pool.Summary
					body = append(body, st.overlayMuted.Render(" "+truncateText(line, innerWidth-1)))
				}
			}
		}
		if len(res.Skipped) > 0 {
			body = append(body, "", st.overlayWarn.Render(" "+truncateText(fmt.Sprintf("Skipped %d run(s) for safety (pending cleanup or dirty worktree)", len(res.Skipped)), innerWidth-1)))
		}
		if !p.canExecute() {
			body = append(body, "", st.overlayMuted.Render(" Nothing to prune with current filters (try toggling 'a' for all ages)."))
		}
	}

	primary := " enter prune now "
	if !p.canExecute() {
		primary = ""
	}
	hint := "a/p/s/f/o toggle · r refresh · enter prune · esc cancel"
	cancel := " esc cancel "
	if p.applying {
		hint = "pruning in progress...  esc cancel"
		primary = ""
		cancel = " esc cancel "
	}

	return renderOverlayFrame(st, overlaySpec{
		title:        "prune storage & worktrees",
		subtitle:     subtitle,
		body:         body,
		hint:         hint,
		primaryLabel: primary,
		cancelLabel:  cancel,
		minBodyLines: 12,
		boxWidth:     boxWidth,
		maxHeight:    maxHeight,
	})
}

func formatHumanBytes(n int64) string {
	if n <= 0 {
		return "0 B"
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 4; v /= unit {
		div *= unit
		exp++
	}
	suffixes := []string{"KiB", "MiB", "GiB", "TiB", "PiB"}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), suffixes[exp])
}
