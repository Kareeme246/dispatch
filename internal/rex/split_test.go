package rex

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestSplitBlockArgsLocalAndRemote(t *testing.T) {
	runner := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"block_id":"blk-review-1"}`)},
			{stdout: []byte(`{"block":{"id":"blk-review-2"}}`)},
		},
	}
	client := NewClient(runner)

	id1, err := client.SplitBlock(context.Background(), SplitBlockOptions{
		AnchorBlockID: "blk-agent-1",
		SessionID:     "sess-1",
		Cwd:           "/repo/wt",
		Label:         "review",
		KeepOpen:      true,
		Focus:         false,
		Command:       []string{"no-mistakes", "axi", "run", "--intent", "add feature"},
	})
	if err != nil {
		t.Fatalf("SplitBlock local error: %v", err)
	}
	if id1 != "blk-review-1" {
		t.Fatalf("got block id %q, want blk-review-1", id1)
	}
	wantLocal := []string{
		"split", "--split=right",
		"-b", "blk-agent-1",
		"-s", "sess-1",
		"-c", "/repo/wt",
		"--label", "review",
		"--keep-open",
		"--focus=false",
		"--json",
		"--", "no-mistakes", "axi", "run", "--intent", "add feature",
	}
	if !reflect.DeepEqual(runner.calls[0].args, wantLocal) {
		t.Fatalf("local args mismatch:\ngot:  %v\nwant: %v", runner.calls[0].args, wantLocal)
	}

	id2, err := client.SplitBlock(context.Background(), SplitBlockOptions{
		RexHost:       "pro16",
		AnchorBlockID: "blk-agent-2",
		Direction:     "below",
		Cwd:           "~/wt-2",
		Label:         "review",
		KeepOpen:      true,
		Focus:         true,
		Command:       []string{"no-mistakes"},
	})
	if err != nil {
		t.Fatalf("SplitBlock remote error: %v", err)
	}
	if id2 != "blk-review-2" {
		t.Fatalf("got block id %q, want blk-review-2", id2)
	}
	wantRemote := []string{
		"-S", "pro16",
		"split", "--split=below",
		"-b", "blk-agent-2",
		"-c", "~/wt-2",
		"--label", "review",
		"--keep-open",
		"--json",
		"--", "no-mistakes",
	}
	if !reflect.DeepEqual(runner.calls[1].args, wantRemote) {
		t.Fatalf("remote args mismatch:\ngot:  %v\nwant: %v", runner.calls[1].args, wantRemote)
	}
}

func TestSplitBlockJSONParsingVariantsAndErrors(t *testing.T) {
	cases := []struct {
		name    string
		resp    response
		wantID  string
		wantErr string
	}{
		{
			name:   "top-level block_id",
			resp:   response{stdout: []byte(`{"block_id":"blk-a"}`)},
			wantID: "blk-a",
		},
		{
			name:   "top-level id",
			resp:   response{stdout: []byte(`{"id":"blk-b"}`)},
			wantID: "blk-b",
		},
		{
			name:   "nested block.block_id",
			resp:   response{stdout: []byte(`{"block":{"block_id":"blk-c"}}`)},
			wantID: "blk-c",
		},
		{
			name:   "nested block.id",
			resp:   response{stdout: []byte(`{"block":{"id":"blk-d"}}`)},
			wantID: "blk-d",
		},
		{
			name:    "empty block id",
			resp:    response{stdout: []byte(`{"block":{}}`)},
			wantErr: "empty block_id",
		},
		{
			name:    "invalid json",
			resp:    response{stdout: []byte(`not-json`)},
			wantErr: "parse rex split json",
		},
		{
			name:    "command failure",
			resp:    response{stderr: []byte("anchor block not found"), err: errors.New("exit status 1")},
			wantErr: "anchor block not found",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{responses: []response{tc.resp}}
			client := NewClient(runner)
			got, err := client.SplitBlock(context.Background(), SplitBlockOptions{AnchorBlockID: "blk-anchor"})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got id=%q err=%v", tc.wantErr, got, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.wantID {
				t.Fatalf("got %q, want %q", got, tc.wantID)
			}
		})
	}
}
