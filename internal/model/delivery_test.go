package model

import "testing"

func TestResolveDeliveryMapsEveryOldMethod(t *testing.T) {
	cases := map[string]Delivery{
		"":             {},
		"adversarial":  {Review: "adversarial", Merge: MergeYolo},
		"human-review": {Review: "self", Merge: MergeHuman},
		"direct-pr":    {Review: "self", Merge: MergeYolo},
		"ship-it":      {Review: "ship-it", Merge: MergeHuman},
	}
	for method, want := range cases {
		if got := ResolveDelivery(method); got != want {
			t.Errorf("ResolveDelivery(%q) = %+v, want %+v", method, got, want)
		}
		if got := ResolveDelivery(method).LegacyMethod(); got != method {
			t.Errorf("%q came back as %q for an older daemon", method, got)
		}
	}
}

func TestLegacyMethodNeverLetsAnOlderDaemonMergeAHumanReviewRun(t *testing.T) {
	for _, review := range []string{ReviewAdversarial, ReviewSelf, LegacyDeliveryDirectPR, "ship-it"} {
		method := Delivery{Review: review, Merge: MergeHuman}.LegacyMethod()
		if ResolveDelivery(method).Merge != MergeHuman {
			t.Errorf("review %q with human merge is sent as %q, which merges on an older daemon", review, method)
		}
	}
}

func TestRunDeliveryPrefersNewFieldsAndIgnoresDesignRuns(t *testing.T) {
	run := Run{Task: TaskImplement, DeliveryMethod: "human-review", ReviewMethod: ReviewAdversarial, MergePolicy: MergeHuman}
	if got := run.Delivery(); got != (Delivery{Review: ReviewAdversarial, Merge: MergeHuman}) {
		t.Fatalf("got %+v", got)
	}
	if got := (Run{Task: TaskDesign, DeliveryMethod: "lavish-axi"}).Delivery(); got != (Delivery{}) {
		t.Fatalf("a design run delivers nothing, got %+v", got)
	}
}

func TestAwaitingMergeIsLiveWithoutHoldingAHost(t *testing.T) {
	run := Run{Status: RunAwaitingMerge}
	if !run.Status.IsLive() || run.Status.IsTerminal() || run.Status.IsActive() || run.HoldsHostSlot() {
		t.Fatal("awaiting merge must be live, agentless and off the host")
	}
	if !run.NeedsAttention() || !ValidRunStatus(RunAwaitingMerge) || run.Status.Label() != "awaiting merge" {
		t.Fatal("awaiting merge must end a default run wait and be a known status")
	}
}

func TestCanReleaseAgentNeedsHumanMergeAndOpenPR(t *testing.T) {
	base := Run{Task: TaskImplement, Status: RunIdle, PRNumber: 5, PRState: "open", MergePolicy: MergeHuman, ReviewMethod: ReviewSelf}
	if !base.CanReleaseAgent() {
		t.Fatal("expected an idle human-review run with an open PR to be releasable")
	}
	for name, change := range map[string]func(*Run){
		"yolo":     func(r *Run) { r.MergePolicy = MergeYolo },
		"no pr":    func(r *Run) { r.PRNumber = 0 },
		"merged":   func(r *Run) { r.PRState = "merged" },
		"queued":   func(r *Run) { r.Status = RunQueued },
		"awaiting": func(r *Run) { r.Status = RunAwaitingMerge },
	} {
		run := base
		change(&run)
		if run.CanReleaseAgent() {
			t.Errorf("%s: expected no release offer", name)
		}
	}
}
