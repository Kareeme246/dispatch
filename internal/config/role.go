package config

const (
	RoleMaster = "master"
	RoleServer = "server"

	DefaultMaxRuns = 3
)

func (c *Config) IsServer() bool {
	return c != nil && c.Role == RoleServer
}

func (c *Config) RunLimit() int {
	if c.MaxRuns != nil && *c.MaxRuns >= 0 {
		return *c.MaxRuns
	}
	return DefaultMaxRuns
}
