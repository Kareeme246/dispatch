package tui

import (
	"errors"
	"strings"
	"testing"
)

func TestEnterAndJumpKeySurfaceRemoteControlErrorOnFocusFailure(t *testing.T) {
	m, daemon, _, _ := newTestHarnessModel(t)
	m.activePane = paneMain
	m.selectedProjectName = "alpha"
	m.selectMainTab(tabAgents)
	selectAgentByID(t, m, "run-1")

	pumpCmd(m, sendKey(m, "enter"))
	if len(daemon.focusedIDs) != 1 || daemon.focusedIDs[0] != "run-1" {
		t.Fatalf("expected Enter to focus run-1, got %v", daemon.focusedIDs)
	}
	if m.toastErr || !strings.Contains(m.toastText, "Jumped to the agent's Rex block for run run-1") {
		t.Fatalf("expected jump toast on success, got %q err=%v", m.toastText, m.toastErr)
	}

	daemon.focusErr = errors.New("remote control is off in Rex.app on this machine, so dispatch cannot jump to the agent on this machine. Turn on Remote Control in Rex.app Settings under General, then jump again")
	pumpCmd(m, sendKey(m, "b"))
	if len(daemon.focusedIDs) != 2 || daemon.focusedIDs[1] != "run-1" {
		t.Fatalf("expected b to focus run-1, got %v", daemon.focusedIDs)
	}
	if !m.toastErr || !strings.Contains(m.toastText, "remote control is off") {
		t.Fatalf("expected error toast with Remote Control message, got %q err=%v", m.toastText, m.toastErr)
	}
	if m.runDetail == nil {
		t.Fatalf("expected focus failure to open runDetailView with actionable error")
	}
	detail := viewText(m)
	if !strings.Contains(detail, "Remote Control in Rex.app Settings") {
		t.Fatalf("expected Remote Control guidance in runDetailView:\n%s", detail)
	}
}
