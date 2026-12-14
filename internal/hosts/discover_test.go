package hosts

import (
	"context"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/rex"
)

func TestDiscoverListsRexAndTailscaleMachinesNotYetAdded(t *testing.T) {
	runner := &fakeRunner{fn: func(name string, args []string) ([]byte, []byte, error) {
		switch {
		case name == "rex" && len(args) > 0 && args[0] == "hosts":
			return []byte(`{"hosts":[
				{"host":{"id":"h1","label":"pro16","endpoints":["https://pro16-rex.example.ts.net"]}},
				{"host":{"id":"h2","label":"studio","endpoints":["https://studio-rex.example.ts.net"]}}]}`), nil, nil
		case name == "tailscale":
			return []byte(`{"Self":{"HostName":"laptop","DNSName":"laptop.example.ts.net.","Online":true},"Peer":{
				"a":{"HostName":"studio","DNSName":"studio.example.ts.net.","OS":"macOS","Online":true},
				"b":{"HostName":"gpu-box","DNSName":"gpu-box.example.ts.net.","OS":"linux","Online":true},
				"c":{"HostName":"pro16-rex","DNSName":"pro16-rex.example.ts.net.","Online":true},
				"e":{"HostName":"pro16-cli","DNSName":"pro16-cli.example.ts.net.","OS":"macOS","Online":true},
				"f":{"HostName":"phone","DNSName":"phone.example.ts.net.","OS":"iOS","Online":true},
				"d":{"HostName":"old-mini","DNSName":"old-mini.example.ts.net.","Online":false}}}`), nil, nil
		}
		return nil, nil, nil
	}}
	mgr := NewManager(config.DefaultConfig(t.TempDir()), runner, rex.NewClient(runner), nil, nil)

	got := mgr.Discover(context.Background(), []string{"local", "PRO16"})
	if len(got) != 2 {
		t.Fatalf("expected studio (Rex) and gpu-box (Tailscale), got %+v", got)
	}
	if got[0].Alias != "studio" || got[0].Source != "Rex" || got[0].Endpoint != "https://studio-rex.example.ts.net" || got[0].NeedsRexSetup {
		t.Fatalf("expected the Rex-paired studio first with its Rex endpoint, got %+v", got[0])
	}
	if got[1].Alias != "gpu-box" || got[1].Source != "Tailscale" || got[1].Endpoint != "ssh://gpu-box.example.ts.net" || !got[1].NeedsRexSetup || got[1].Detail != "linux · online" {
		t.Fatalf("expected the online Tailscale peer gpu-box over ssh with Rex setup, got %+v", got[1])
	}
}
