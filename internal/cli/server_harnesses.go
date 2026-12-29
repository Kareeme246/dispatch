package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (a *app) serverHarnesses(ctx context.Context, name string) ([]harness.HarnessInfo, error) {
	if hc, known := a.hosts.Find(name); known {
		name = hc.Alias
	}
	if err := a.ensureDaemon(ctx); err != nil {
		return nil, err
	}
	servers, err := a.client.ListServers(ctx)
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(servers, func(s model.HostMetrics) bool { return strings.EqualFold(s.Alias, name) })
	switch {
	case at < 0:
		return nil, fmt.Errorf("host %s is not known", name)
	case servers[at].Link == model.LinkNotSetUp:
		return nil, fmt.Errorf("host %s is not set up; run dispatch server setup %s", name, name)
	case servers[at].Link != string(link.Ready):
		return nil, &link.OfflineError{Alias: name, State: link.State(servers[at].Link)}
	}
	list := a.harnesses.DetectLocal(ctx)
	out := make([]harness.HarnessInfo, 0, len(servers[at].Harnesses))
	for _, found := range servers[at].Harnesses {
		info := harness.HarnessInfo{Name: found}
		if known := slices.IndexFunc(list, func(h harness.HarnessInfo) bool { return h.Name == found }); known >= 0 {
			info = list[known]
		}
		info.Installed, info.Enabled = true, true
		out = append(out, info)
	}
	return out, nil
}
