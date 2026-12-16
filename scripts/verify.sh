#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

GOLANGCI_LINT_VERSION="2.15.0"

step() {
  local name="$1"
  shift
  printf '\n==> %s\n' "$name"
  if ! "$@"; then
    printf '\nverify: %s failed\n' "$name" >&2
    exit 1
  fi
}

gofmt_clean() {
  local unformatted
  unformatted="$(gofmt -l .)"
  if [ -n "$unformatted" ]; then
    printf 'unformatted Go files:\n%s\n' "$unformatted" >&2
    return 1
  fi
}

golangci_lint() {
  go run "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v${GOLANGCI_LINT_VERSION}" run ./...
}

lint_tier() {
  step "guardrails" go run ./scripts/guardrails
  step "gofmt" gofmt_clean
  step "go vet" go vet ./...
  step "golangci-lint" golangci_lint
}

test_tier() {
  step "tests" go test -race -count=1 ./...
}

case "${1:-all}" in
  lint) lint_tier ;;
  test) test_tier ;;
  all)
    lint_tier
    test_tier
    ;;
  *)
    echo "usage: scripts/verify.sh [lint|test|all]" >&2
    exit 2
    ;;
esac
printf '\nverify: all checks passed\n'
