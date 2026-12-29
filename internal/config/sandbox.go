package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
	"gopkg.in/yaml.v3"
)

const (
	defaultSandboxMemory = "8g"
	defaultSandboxCPUs   = 4
)

var (
	SandboxAgents = []string{"claude", "codex", "agy"}

	sandboxMemory = regexp.MustCompile(`^[1-9][0-9]{0,6}[mg]$`)
	hostLabel     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	numericLabel  = regexp.MustCompile(`^(0x[0-9a-f]*|[0-9]+)$`)

	hostNames = []string{"localhost", "local", "internal", "localdomain", "home.arpa", "lan"}
)

type SandboxConfig struct {
	Provider   model.SandboxProvider `yaml:"provider,omitempty" json:"provider,omitempty"`
	Memory     string                `yaml:"memory,omitempty" json:"memory,omitempty"`
	CPUs       int                   `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	AllowHosts []string              `yaml:"allow_hosts,omitempty" json:"allow_hosts,omitempty"`
	Image      map[string]string     `yaml:"image,omitempty" json:"image,omitempty"`
}

func (s SandboxConfig) MemoryLimit() string {
	if s.Memory == "" {
		return defaultSandboxMemory
	}
	return s.Memory
}

func (s SandboxConfig) CPULimit() int {
	if s.CPUs == 0 {
		return defaultSandboxCPUs
	}
	return s.CPUs
}

func (s SandboxConfig) Validate() error {
	if _, err := model.ParseSandboxProvider(string(s.Provider)); err != nil {
		return err
	}
	if s.Memory != "" && !sandboxMemory.MatchString(s.Memory) {
		return fmt.Errorf("sandbox.memory %q is not a size such as 8g or 4096m", s.Memory)
	}
	if s.CPUs < 0 {
		return fmt.Errorf("sandbox.cpus cannot be negative")
	}
	for _, host := range s.AllowHosts {
		if err := ValidSandboxHost(host); err != nil {
			return err
		}
	}
	for agent := range s.Image {
		if !slices.Contains(SandboxAgents, agent) {
			return fmt.Errorf("sandbox.image has no agent %q (valid: %s)", agent, strings.Join(SandboxAgents, ", "))
		}
	}
	return nil
}

func ValidSandboxHost(raw string) error {
	refuse := func(why string) error {
		return fmt.Errorf("sandbox.allow_hosts: %q %s", raw, why)
	}
	host, port, hasPort := strings.Cut(raw, ":")
	if hasPort {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return refuse("is not a host name with an optional port")
		}
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.IsPrivate() || !addr.IsGlobalUnicast() {
			return refuse("is a local or private address")
		}
		return nil
	}
	labels := strings.Split(strings.TrimPrefix(host, "*."), ".")
	for _, label := range labels {
		if !hostLabel.MatchString(label) {
			return refuse("is not a lower-case host name")
		}
	}
	for _, name := range hostNames {
		if host == name || strings.HasSuffix(host, "."+name) {
			return refuse("can reach this machine or its network")
		}
	}
	if len(labels) < 2 || numericLabel.MatchString(labels[len(labels)-1]) {
		return refuse("is not a public host name")
	}
	return nil
}

func ReadSandbox(baseDir string) (SandboxConfig, error) {
	data, err := os.ReadFile(filepath.Join(baseDir, "config.yaml"))
	if err != nil {
		return SandboxConfig{}, fmt.Errorf("read the sandbox setting: %w", err)
	}
	var file struct {
		Sandbox yaml.Node `yaml:"sandbox"`
	}
	if err := yaml.Unmarshal(data, &file); err != nil {
		return SandboxConfig{}, fmt.Errorf("read the sandbox setting: %w", err)
	}
	settings := SandboxConfig{}
	if !file.Sandbox.IsZero() {
		section, err := yaml.Marshal(&file.Sandbox)
		if err != nil {
			return SandboxConfig{}, fmt.Errorf("read the sandbox setting: %w", err)
		}
		dec := yaml.NewDecoder(bytes.NewReader(section))
		dec.KnownFields(true)
		if err := dec.Decode(&settings); err != nil && !errors.Is(err, io.EOF) {
			return SandboxConfig{}, fmt.Errorf("read the sandbox setting: %w", err)
		}
	}
	if settings.Provider == "" {
		settings.Provider = model.SandboxNone
	}
	if err := settings.Validate(); err != nil {
		return SandboxConfig{}, fmt.Errorf("read the sandbox setting: %w", err)
	}
	return settings, nil
}
