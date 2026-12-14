package model

import "testing"

func TestHostDisplayName(t *testing.T) {
	hosts := []HostMetrics{{Alias: "local", Host: "Mac.lan"}, {Alias: "studio", Host: "mac-studio.tail.ts.net"}}
	cases := map[string]string{
		"pro16.local":            "pro16",
		"pro16":                  "pro16",
		"Mac.lan":                "local",
		"mac-studio.tail.ts.net": "studio",
		"local":                  "local",
		"auto":                   "auto",
		"dev@worker1.example":    "worker1",
		"100.64.0.7":             "100.64.0.7",
		"":                       "",
	}
	for in, want := range cases {
		if got := HostDisplayName(in, hosts); got != want {
			t.Errorf("HostDisplayName(%q) = %q, want %q", in, got, want)
		}
	}
}
