package ipc

import (
	"context"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

const importTimeout = 5 * time.Minute

func (c *Client) ListServers(ctx context.Context) ([]model.HostMetrics, error) {
	var out []model.HostMetrics
	err := c.call(ctx, "servers.list", nil, &out)
	return out, err
}

func (c *Client) LimitServer(ctx context.Context, alias string, maxRuns *int) (ServerState, error) {
	var out ServerState
	err := c.call(ctx, "servers.limit", ServerLimitParams{Alias: alias, MaxRuns: maxRuns}, &out)
	return out, err
}

func (c *Client) ImportToServer(ctx context.Context, alias string) (ServerImportResult, error) {
	var out ServerImportResult
	ctx, cancel := withDefaultTimeout(ctx, importTimeout)
	defer cancel()
	err := c.call(ctx, "servers.import", ServerAliasParams{Alias: alias}, &out)
	return out, err
}

func (c *Client) ForgetServer(ctx context.Context, alias string, force bool) ([]string, error) {
	var out []string
	err := c.call(ctx, "servers.forget", ServerAliasParams{Alias: alias, Force: force}, &out)
	return out, err
}

func (c *Client) SyncRunFiles(ctx context.Context, id string) error {
	return c.call(ctx, "run.sync_files", RunIDParams{ID: id}, nil)
}
