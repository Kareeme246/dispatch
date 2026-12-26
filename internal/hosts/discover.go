package hosts

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

type Candidate struct {
	Alias         string
	Endpoint      string
	Source        string
	Detail        string
	NeedsRexSetup bool
}

type tailscaleStatus struct {
	Self *tailscalePeer           `json:"Self"`
	Peer map[string]tailscalePeer `json:"Peer"`
}

type tailscalePeer struct {
	HostName string `json:"HostName"`
	DNSName  string `json:"DNSName"`
	OS       string `json:"OS"`
	Online   bool   `json:"Online"`
}

func (m *Manager) Discover(ctx context.Context, existingAliases []string) []Candidate {
	out, _ := m.DiscoverWithError(ctx, existingAliases)
	return out
}

func (m *Manager) DiscoverWithError(ctx context.Context, existingAliases []string) ([]Candidate, error) {
	taken := make(map[string]bool, len(existingAliases))
	for _, a := range existingAliases {
		taken[normalizeAlias(a)] = true
	}
	var out []Candidate
	var errs []string

	if m.rexClient != nil {
		remotes, err := m.rexClient.Hosts(ctx)
		if err != nil {
			errs = append(errs, "rex: "+err.Error())
		} else {
			for _, h := range remotes {
				alias := normalizeAlias(h.Label)
				if alias == "" || taken[alias] || len(h.Endpoints) == 0 {
					continue
				}
				taken[alias] = true
				out = append(out, Candidate{
					Alias:    alias,
					Endpoint: h.Endpoints[0],
					Source:   "Rex",
					Detail:   "paired with Rex",
				})
			}
		}
	}

	if stdout, _, err := m.runner.Run(ctx, "", "tailscale", "status", "--json"); err != nil {
		errs = append(errs, "tailscale: "+err.Error())
	} else {
		var st tailscaleStatus
		if jsonErr := json.Unmarshal(stdout, &st); jsonErr != nil {
			errs = append(errs, "tailscale: invalid status output")
		} else {
			peers := make([]Candidate, 0, len(st.Peer))
			for _, p := range st.Peer {
				dns := strings.TrimSuffix(strings.TrimSpace(p.DNSName), ".")
				alias := normalizeAlias(shortAlias(dns))
				if !p.Online || dns == "" || alias == "" || taken[alias] || isRexServiceNode(alias) || isMobileOS(p.OS) {
					continue
				}
				taken[alias] = true
				detail := "online"
				if p.OS != "" {
					detail = fmt.Sprintf("%s · online", p.OS)
				}
				peers = append(peers, Candidate{
					Alias:         alias,
					Endpoint:      "ssh://" + dns,
					Source:        "Tailscale",
					Detail:        detail,
					NeedsRexSetup: true,
				})
			}
			sort.Slice(peers, func(i, j int) bool { return peers[i].Alias < peers[j].Alias })
			out = append(out, peers...)
		}
	}
	var err error
	if len(errs) > 0 {
		err = fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return out, err
}

func isRexServiceNode(alias string) bool {
	return strings.HasSuffix(alias, "-rex") || strings.HasSuffix(alias, "-cli")
}

func isMobileOS(osName string) bool {
	switch strings.ToLower(strings.TrimSpace(osName)) {
	case "ios", "android":
		return true
	}
	return false
}

func normalizeAlias(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}
