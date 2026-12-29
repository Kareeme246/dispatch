# Security Policy

## Reporting a Vulnerability

Please report security vulnerabilities privately through GitHub's Security Advisories tab on `Kareeme246/dispatch` rather than opening a public issue.

## Security Practices

- **Supply-chain hardening**: All GitHub Actions are pinned to immutable 40-character commit SHAs, workflows run with minimal per-job permissions (`permissions: {}` default, `persist-credentials: false`), and external contributor PR workflows require explicit maintainer approval.
- **Vulnerability scanning & dependency management**: Every PR and push to `main` runs `govulncheck`, `golangci-lint`, `go vet`, and `-race` tests. Go modules and GitHub Actions follow a stay-and-patch approach—staying on pinned versions and updating deliberately for security fixes rather than taking automated routine bumps—to limit supply-chain exposure.
- **Least-privilege local runtime**: `dispatch` delegates GitHub authentication to `gh-axi` / `gh`, remote execution and port proxying to Rex Server, and capacity telemetry to agentless SSH via `resource-monitor-axi` - no raw GitHub tokens are stored in `~/.dispatch/` and no custom daemon is installed on remote workers.
