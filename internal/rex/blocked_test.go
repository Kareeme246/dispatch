package rex

import (
	"context"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestInspectBlockStatePrefersTheBlockedRecord(t *testing.T) {
	runner := &fakeRunner{responses: []response{
		{stdout: []byte(`{"records":[
			{"state":"blocked","kind":"permission","app":"claude-code","msg":"approve Bash: ls","updated_at":"2026-12-25T19:42:30Z"},
			{"id":"sub1","state":"working","app":"claude-code","updated_at":"2026-12-25T19:43:30Z"}]}`)},
		{stdout: []byte(`{"running":true}`)},
	}}
	state, err := NewClient(runner).InspectBlockState(context.Background(), "", "block:b1")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != model.RunBlocked || state.BlockedOn != model.BlockedOnPermission || state.RequestID != "@2026-12-25T19:42:30Z" {
		t.Fatalf("a busy sub-agent hid the blocked agent: %+v", state)
	}
}
