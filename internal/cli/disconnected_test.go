package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestLiveRunSummaryCountsDisconnectedSeparately(t *testing.T) {
	got := liveRunSummary([]model.Run{{Status: model.RunDisconnected}, {Status: model.RunWorking}, {Status: model.RunDisconnected}})
	if got != "1 working, 2 disconnected (dispatch run ls)" {
		t.Fatalf("unexpected summary %q", got)
	}
}

func TestBulkResumeHintsMatchOutcome(t *testing.T) {
	failed := ipc.ResumeAllResult{Failed: []ipc.ResumeFailure{{RunID: "run-1", Error: "host pro16 is unreachable"}}}
	for _, tc := range []struct {
		name        string
		res         ipc.ResumeAllResult
		interrupted bool
		noneFound   bool
	}{
		{"interrupted all failed", failed, true, false},
		{"all failed", failed, false, false},
		{"interrupted none", ipc.ResumeAllResult{}, true, true},
		{"none", ipc.ResumeAllResult{}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			a := &app{stdout: &out}
			if err := a.writeResumeAllOutput(tc.res, tc.interrupted); err != nil {
				t.Fatal(err)
			}
			text := out.String()
			if strings.Contains(text, "were found to resume") != tc.noneFound || strings.Contains(text, "dispatch run inspect <id>") == tc.noneFound {
				t.Fatalf("misleading hint:\n%s", text)
			}
		})
	}
}
