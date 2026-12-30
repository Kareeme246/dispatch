package rex

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestSubmitTextEndsTheFlagsBeforeTheText(t *testing.T) {
	runner := &fakeRunner{}
	if err := NewClient(runner).SubmitText(context.Background(), "", "block:b1", "- one\n- two"); err != nil {
		t.Fatal(err)
	}
	want := []string{"send", "--submit", "-b", "block:b1", "--", "- one\n- two"}
	if len(runner.calls) != 1 || !slices.Equal(runner.calls[0].args, want) {
		t.Fatalf("ran %+v, want %q", runner.calls, want)
	}
}

func TestSubmitTextErrorsLeaveTheTextOut(t *testing.T) {
	failure := errors.New("exit 1")
	runner := &fakeRunner{responses: []response{{stderr: []byte("block not found"), err: failure}}}
	err := NewClient(runner).SubmitText(context.Background(), "", "block:b1", "my private note")
	if !errors.Is(err, failure) || !strings.Contains(err.Error(), "block not found") || strings.Contains(err.Error(), "private") {
		t.Fatalf("got %v", err)
	}
}
