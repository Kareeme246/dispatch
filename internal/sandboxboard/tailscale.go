package sandboxboard

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const tailscaleProbeLimit = 2 * time.Second

type TailscaleNet struct {
	IPv4    string
	DNSName string
}

func DetectTailscale(ctx context.Context) (TailscaleNet, bool) {
	bin := findTailscaleBinary()
	if bin == "" {
		return TailscaleNet{}, false
	}
	probeCtx, cancel := context.WithTimeout(ctx, tailscaleProbeLimit)
	defer cancel()
	out, err := exec.CommandContext(probeCtx, bin, "status", "--json").Output()
	if err != nil {
		return TailscaleNet{}, false
	}
	return parseTailscaleStatus(out)
}

func findTailscaleBinary() string {
	if path, err := exec.LookPath("tailscale"); err == nil {
		return path
	}
	if runtime.GOOS == "darwin" {
		const appPath = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
		if info, err := os.Stat(appPath); err == nil && !info.IsDir() {
			return appPath
		}
	}
	return ""
}

func parseTailscaleStatus(raw []byte) (TailscaleNet, bool) {
	var status struct {
		BackendState   string `json:"BackendState"`
		CurrentTailnet struct {
			MagicDNSEnabled bool `json:"MagicDNSEnabled"`
		} `json:"CurrentTailnet"`
		Self struct {
			TailscaleIPs []string `json:"TailscaleIPs"`
			DNSName      string   `json:"DNSName"`
		} `json:"Self"`
	}
	if err := json.Unmarshal(raw, &status); err != nil {
		return TailscaleNet{}, false
	}
	if !strings.EqualFold(status.BackendState, "Running") {
		return TailscaleNet{}, false
	}
	var ipv4 string
	for _, rawIP := range status.Self.TailscaleIPs {
		addr, err := netip.ParseAddr(strings.TrimSpace(rawIP))
		if err == nil && addr.Is4() {
			ipv4 = addr.String()
			break
		}
	}
	if ipv4 == "" {
		return TailscaleNet{}, false
	}
	dnsName := strings.TrimSuffix(strings.TrimSpace(status.Self.DNSName), ".")
	if !status.CurrentTailnet.MagicDNSEnabled {
		dnsName = ""
	}
	return TailscaleNet{IPv4: ipv4, DNSName: dnsName}, true
}
