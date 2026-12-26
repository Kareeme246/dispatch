package model

import "strings"

type MergePolicy string

const (
	ReviewAdversarial = "adversarial"
	ReviewSelf        = "self"

	MergeYolo  MergePolicy = "yolo"
	MergeHuman MergePolicy = "human"

	LegacyDeliveryHumanReview = "human-review"
	LegacyDeliveryDirectPR    = "direct-pr"
)

var AllMergePolicies = []MergePolicy{MergeYolo, MergeHuman}

func ParseMergePolicy(raw string) (MergePolicy, bool) {
	policy := MergePolicy(strings.ToLower(strings.TrimSpace(raw)))
	return policy, policy == MergeYolo || policy == MergeHuman
}

func (p MergePolicy) Label() string {
	switch p {
	case MergeYolo:
		return "YOLO"
	case MergeHuman:
		return "Human review"
	default:
		return string(p)
	}
}

type Delivery struct {
	Review string
	Merge  MergePolicy
}

func ResolveDelivery(method string) Delivery {
	method = strings.TrimSpace(method)
	switch strings.ToLower(method) {
	case "":
		return Delivery{}
	case ReviewAdversarial:
		return Delivery{Review: ReviewAdversarial, Merge: MergeYolo}
	case LegacyDeliveryHumanReview:
		return Delivery{Review: ReviewSelf, Merge: MergeHuman}
	case LegacyDeliveryDirectPR:
		return Delivery{Review: ReviewSelf, Merge: MergeYolo}
	default:
		return Delivery{Review: method, Merge: MergeHuman}
	}
}

func (d Delivery) LegacyMethod() string {
	switch d.Review {
	case "":
		return ""
	case ReviewAdversarial, ReviewSelf, LegacyDeliveryDirectPR:
		switch {
		case d.Merge != MergeYolo:
			return LegacyDeliveryHumanReview
		case d.Review == ReviewAdversarial:
			return ReviewAdversarial
		default:
			return LegacyDeliveryDirectPR
		}
	default:
		return d.Review
	}
}

func (d Delivery) Or(fallback Delivery) Delivery {
	if d.Review == "" {
		d.Review = fallback.Review
	}
	if d.Merge == "" {
		d.Merge = fallback.Merge
	}
	return d
}

func (t TaskType) Delivers() bool {
	return t == TaskImplement || t == TaskDesignImplement
}

func (r Run) Delivery() Delivery {
	if !r.Task.Delivers() {
		return Delivery{}
	}
	return Delivery{Review: r.ReviewMethod, Merge: r.MergePolicy}.Or(ResolveDelivery(r.DeliveryMethod))
}

func (r Run) HasOpenPR() bool {
	return r.PRNumber > 0 && strings.EqualFold(strings.TrimSpace(r.PRState), "open")
}

func (r Run) CanReleaseAgent() bool {
	switch r.Status {
	case RunWorking, RunBlocked, RunIdle, RunDisconnected, RunParked:
		return r.HasOpenPR() && r.Delivery().Merge == MergeHuman
	default:
		return false
	}
}
