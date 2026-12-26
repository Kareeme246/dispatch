package harness

import (
	"strings"

	"github.com/Kareeme246/dispatch/internal/approval"
)

func (r *Registry) ApprovalProfile(harnessName string) (approval.Profile, bool) {
	profile, ok := approval.ForAdapter(r.AdapterFor(harnessName))
	if !ok {
		return approval.Profile{}, false
	}
	hc, found := r.Get(strings.TrimSpace(harnessName))
	if !found {
		return profile, true
	}
	if hc.Approval.Disabled {
		return approval.Profile{}, false
	}
	if len(hc.Approval.Approve) > 0 {
		profile.Keys.Approve = hc.Approval.Approve
	}
	if len(hc.Approval.Deny) > 0 {
		profile.Keys.Deny = hc.Approval.Deny
	}
	return profile, true
}
