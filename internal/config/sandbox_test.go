package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestReadSandboxRefusesWhatItCannotUnderstand(t *testing.T) {
	for name, tc := range map[string]struct {
		file string
		want model.SandboxProvider
	}{
		"no section":        {"role: master\n", model.SandboxNone},
		"none":              {"sandbox:\n  provider: none\n", model.SandboxNone},
		"docker":            {"sandbox:\n  provider: docker\n  memory: 8g\n  cpus: 4\n", model.SandboxDocker},
		"openshell":         {"sandbox:\n  provider: openshell\n  allow_hosts: [registry.example.com, '*.example.org:8443']\n", model.SandboxOpenShell},
		"tart":              {"sandbox:\n  provider: tart\n  max_vms: 2\n  tart_base_image: ghcr.io/cirruslabs/macos-sequoia-xcode:latest\n", model.SandboxTart},
		"tart too many vms": {"sandbox:\n  provider: tart\n  max_vms: 3\n", ""},
		"tart bad base":     {"sandbox:\n  provider: tart\n  tart_base_image: bad image\n", ""},
		"unknown provider":  {"sandbox:\n  provider: podman\n", ""},
		"wrong case":        {"sandbox:\n  provider: Docker\n", ""},
		"misspelled key":    {"sandbox:\n  provder: docker\n", ""},
		"not a section":     {"sandbox: docker\n", ""},
		"provider is a map": {"sandbox:\n  provider: {name: docker}\n", ""},
		"broken file":       {"sandbox: [\n", ""},
		"bad memory":        {"sandbox:\n  provider: docker\n  memory: lots\n", ""},
		"unknown image":     {"sandbox:\n  provider: docker\n  image: {pi: x}\n", ""},
		"local host":        {"sandbox:\n  provider: docker\n  allow_hosts: [localhost]\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(tc.file), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadSandbox(dir)
			if (err != nil) != (tc.want == "") || got.Provider != tc.want {
				t.Fatalf("got %q, %v; want %q", got.Provider, err, tc.want)
			}
		})
	}
	if got, err := ReadSandbox(t.TempDir()); err == nil {
		t.Fatalf("a missing file must refuse, got %+v", got)
	}
}

func TestSandboxSettingSurvivesSaving(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ReadSandbox(dir); err != nil || got.Provider != model.SandboxNone {
		t.Fatalf("a new home must have no sandbox, got %+v, %v", got, err)
	}
	if err := cfg.Update(func(c *Config) {
		c.Sandbox.Provider = model.SandboxOpenShell
		c.Sandbox.AllowHosts = []string{"registry.example.com"}
		c.Sandbox.Image = map[string]string{"claude": "example.com/claude:1"}
	}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(func(c *Config) { c.Theme = "other" }); err != nil {
		t.Fatal(err)
	}
	got, err := ReadSandbox(dir)
	if err != nil || got.Provider != model.SandboxOpenShell || len(got.AllowHosts) != 1 || got.Image["claude"] == "" {
		t.Fatalf("setting was lost: %+v, %v", got, err)
	}
}

func TestSandboxHostsStayOffThisMachine(t *testing.T) {
	for _, host := range []string{
		"localhost", "db.localhost", "127.0.0.1", "10.0.0.5", "192.168.1.1", "169.254.169.254", "0.0.0.0", "127.1", "2130706433", "0x7f.0x1",
		"host.docker.internal", "gateway.docker.internal", "host.containers.internal", "host.openshell.internal", "nas.local", "printer", "*", "*.com",
		"Example.com", "example.com/path", "http://example.com", "example.com:0", "example.com:99999", "a b.com", "", "example.com\nother.com", "user@example.com",
	} {
		if ValidSandboxHost(host) == nil {
			t.Errorf("%q must be refused", host)
		}
	}
	for _, host := range []string{"example.com", "*.example.com", "registry.example.com:5000", "1.1.1.1", "xn--bcher-kva.example"} {
		if err := ValidSandboxHost(host); err != nil {
			t.Errorf("%q must be allowed: %v", host, err)
		}
	}
}
