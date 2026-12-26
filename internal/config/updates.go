package config

import (
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const NoUpdateCheckEnv = "DISPATCH_NO_UPDATE_CHECK"

type UpdatesConfig struct {
	Check *bool `yaml:"check,omitempty" json:"check,omitempty"`
}

func (u UpdatesConfig) CheckEnabled() bool {
	if env := strings.ToLower(strings.TrimSpace(os.Getenv(NoUpdateCheckEnv))); env == "1" || env == "true" || env == "yes" {
		return false
	}
	if u.Check != nil {
		return *u.Check
	}
	return true
}

func (c *Config) UpdateCheckPath() string {
	return filepath.Join(c.BaseDir, "update-check.json")
}

func UpdateChecksEnabled(baseDir string) bool {
	var stored struct {
		Updates UpdatesConfig `yaml:"updates"`
	}
	c := Config{BaseDir: baseDir}
	if data, err := os.ReadFile(c.ConfigPath()); err == nil {
		if yaml.Unmarshal(data, &stored) != nil {
			return UpdatesConfig{}.CheckEnabled()
		}
	}
	return stored.Updates.CheckEnabled()
}
