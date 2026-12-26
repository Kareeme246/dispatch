package tui

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func dispatchFailureCause(err error) string {
	if err == nil {
		return "unknown error"
	}
	if isDaemonUnavailableError(err) {
		return "daemon unavailable: " + err.Error()
	}
	return err.Error()
}

func (m *Model) startRunCmd(req model.DispatchRequest) tea.Cmd {
	cliCmd := formatDispatchCLI(req)
	if m.wizard != nil && m.wizard.newIssue {
		m.wizard.saveDraftToStore()
	}
	if m.daemon == nil {
		if m.wizard != nil {
			m.wizard.submitting = false
			m.wizard.submitErr = "Dispatch failed: daemon unavailable"
		}
		m.setToast("Dispatch failed: daemon unavailable - start dispatch daemon to run", true)
		m.setToastCLI(cliCmd)
		return nil
	}
	if m.wizard != nil {
		m.wizard.submitting = true
		m.wizard.submitErr = ""
		m.wizard.cancelArmed = false
	}
	m.toastCLI = cliCmd
	api := m.daemon
	ctx, seq := m.dispatchReq.begin(10 * time.Second)
	return func() tea.Msg {
		run, err := api.StartRun(ctx, req)
		return runStartedMsg{req: req, run: run, err: err, seq: seq}
	}
}

func isDaemonUnavailableError(err error) bool {
	if err == nil {
		return false
	}
	var netErr *net.OpError
	if errors.As(err, &netErr) {
		return true
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) || errors.Is(err, os.ErrNotExist) || errors.Is(err, io.EOF) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connect daemon socket") || strings.Contains(msg, "daemon unavailable") || strings.Contains(msg, "connection refused")
}

const (
	requestTimeoutQuick     = 20 * time.Second
	requestTimeoutTool      = 5 * time.Minute
	requestTimeoutRunAction = 2 * time.Minute
)

var requestSequence atomic.Int64

func nextRequestSeq() int {
	return int(requestSequence.Add(1))
}

type requestTracker struct {
	seq    int
	cancel context.CancelFunc
}

func (r *requestTracker) begin(timeout time.Duration) (context.Context, int) {
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.seq = nextRequestSeq()
	var ctx context.Context
	if timeout > 0 {
		ctx, r.cancel = context.WithTimeout(context.Background(), timeout)
	} else {
		ctx, r.cancel = context.WithCancel(context.Background())
	}
	return ctx, r.seq
}

func (r *requestTracker) cancelNow() {
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.seq = nextRequestSeq()
}

func (r *requestTracker) accepts(seq int) bool {
	return seq != 0 && seq == r.seq
}

func (r *requestTracker) finish(seq int) bool {
	if !r.accepts(seq) {
		return false
	}
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.seq = nextRequestSeq()
	return true
}

func (m *Model) focusRunCmd(runID string) tea.Cmd {
	if m.daemon == nil {
		m.setToast("Daemon unavailable - cannot focus Rex tab", true)
		if run, ok := m.findRunByID(runID); ok {
			m.openRunDetail(run, "Daemon unavailable - cannot focus Rex tab")
		}
		return nil
	}
	api := m.daemon
	viewerBlock := m.viewerBlock
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, err := api.FocusRun(ctx, runID, viewerBlock)
		return runFocusedMsg{runID: runID, err: err}
	}
}

func appendHostConfigIfMissing(hostsList []model.HostMetrics, hc config.HostConfig) []model.HostMetrics {
	for i := range hostsList {
		if strings.EqualFold(hostsList[i].Alias, hc.Alias) {
			hostsList[i].Host = hc.ResourceHost
			hostsList[i].RexHost = hc.RexHost
			return hostsList
		}
	}
	return append(hostsList, model.HostMetrics{
		Host:    hc.ResourceHost,
		Alias:   hc.Alias,
		Verdict: "unknown",
		RexHost: hc.RexHost,
		Reason:  "configured (" + hc.Transport + ")",
	})
}
