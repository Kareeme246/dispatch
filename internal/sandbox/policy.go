package sandbox

import (
	"os"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var registryHosts = []string{
	"codeload.github.com", "objects.githubusercontent.com", "raw.githubusercontent.com", "release-assets.githubusercontent.com",
	"registry.npmjs.org",
	"pypi.org", "files.pythonhosted.org",
	"proxy.golang.org", "sum.golang.org",
	"crates.io", "index.crates.io", "static.crates.io",
}

type policyFile struct {
	Version    int                    `yaml:"version"`
	Filesystem policyFilesystem       `yaml:"filesystem_policy"`
	Landlock   map[string]string      `yaml:"landlock"`
	Network    map[string]policyRules `yaml:"network_policies"`
}

type policyFilesystem struct {
	IncludeWorkdir bool     `yaml:"include_workdir"`
	ReadOnly       []string `yaml:"read_only"`
	ReadWrite      []string `yaml:"read_write"`
}

type policyRules struct {
	Endpoints []policyEndpoint    `yaml:"endpoints"`
	Binaries  []map[string]string `yaml:"binaries"`
}

type policyEndpoint struct {
	Host              string `yaml:"host"`
	Port              int    `yaml:"port"`
	Protocol          string `yaml:"protocol"`
	Enforcement       string `yaml:"enforcement"`
	Access            string `yaml:"access"`
	AllowEncodedSlash bool   `yaml:"allow_encoded_slash"`
}

func buildPolicy(allowHosts []string) ([]byte, error) {
	endpoints := []policyEndpoint{}
	for _, entry := range append(slices.Clone(registryHosts), allowHosts...) {
		host, rawPort, hasPort := strings.Cut(entry, ":")
		port := 443
		if hasPort {
			parsed, err := strconv.Atoi(rawPort)
			if err != nil {
				return nil, err
			}
			port = parsed
		}
		if slices.ContainsFunc(endpoints, func(e policyEndpoint) bool { return e.Host == host && e.Port == port }) {
			continue
		}
		endpoints = append(endpoints, policyEndpoint{
			Host: host, Port: port, Protocol: "rest", Enforcement: "enforce", Access: "full", AllowEncodedSlash: true,
		})
	}
	return yaml.Marshal(policyFile{
		Version: 1,
		Filesystem: policyFilesystem{
			IncludeWorkdir: true,
			ReadOnly:       []string{"/bin", "/usr", "/lib", "/proc", "/dev/random", "/dev/urandom", "/dev/zero", "/etc", "/var/log"},
			ReadWrite:      []string{"/sandbox", "/tmp", "/var/tmp", "/dev/null", "/dev/ptmx", "/dev/pts", "/dev/shm", "/dev/tty"},
		},
		Landlock: map[string]string{"compatibility": "hard_requirement"},
		Network: map[string]policyRules{
			"dispatch": {Endpoints: endpoints, Binaries: []map[string]string{{"path": "/**"}}},
		},
	})
}

func writePolicy(allowHosts []string) (string, func(), error) {
	policy, err := buildPolicy(allowHosts)
	if err != nil {
		return "", nil, err
	}
	f, err := os.CreateTemp("", "dispatch-policy-*.yaml")
	if err != nil {
		return "", nil, err
	}
	remove := func() { _ = os.Remove(f.Name()) }
	_, err = f.Write(policy)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		remove()
		return "", nil, err
	}
	return f.Name(), remove, nil
}
