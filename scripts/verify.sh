#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

GOLANGCI_LINT_VERSION="2.15.0"
GOVULNCHECK_VERSION="1.11.0"

step() {
  local name="$1"
  shift
  printf '\n==> %s\n' "$name"
  if ! "$@"; then
    printf '\nverify: %s failed\n' "$name" >&2
    exit 1
  fi
}

go_toolchain() {
  local want have
  want="$(awk '$1 == "toolchain" { print $2 }' go.mod)"
  have="$(go env GOVERSION)"
  if [ -z "$want" ]; then
    echo "go.mod has no toolchain directive; pin one with: go mod edit -toolchain=goX.Y.Z" >&2
    return 1
  fi
  if [ "$have" != "$want" ]; then
    printf 'running %s but go.mod pins %s; unset GOTOOLCHAIN=local so Go switches automatically, or install %s\n' "$have" "$want" "$want" >&2
    return 1
  fi
  echo "$have"
}

gofmt_clean() {
  local unformatted
  unformatted="$("$(go env GOROOT)/bin/gofmt" -l .)"
  if [ -n "$unformatted" ]; then
    printf 'unformatted Go files:\n%s\n' "$unformatted" >&2
    return 1
  fi
}

golangci_lint() {
  go run "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v${GOLANGCI_LINT_VERSION}" run ./...
}

govulncheck_scan() {
  go run "golang.org/x/vuln/cmd/govulncheck@v${GOVULNCHECK_VERSION}" ./...
}

cross_compile() {
  local out target status=0
  out="$(mktemp -d)"
  for target in darwin/arm64 darwin/amd64 linux/arm64 linux/amd64; do
    if ! CGO_ENABLED=0 GOOS="${target%/*}" GOARCH="${target#*/}" go build -o "$out/dispatch_${target%/*}_${target#*/}" ./cmd/dispatch; then
      status=1
      break
    fi
  done
  rm -rf "$out"
  return "$status"
}

lint_tier() {
  step "go toolchain" go_toolchain
  step "guardrails" go run ./scripts/guardrails
  step "gofmt" gofmt_clean
  step "go vet" go vet ./...
  step "golangci-lint" golangci_lint
  step "govulncheck" govulncheck_scan
}

test_tier() {
  step "tests" go test -race -count=1 ./...
}

build_tier() {
  step "cross-compile" cross_compile
}

case "${1:-all}" in
  lint) lint_tier ;;
  test) test_tier ;;
  build) build_tier ;;
  all)
    lint_tier
    test_tier
    build_tier
    ;;
  *)
    echo "usage: scripts/verify.sh [lint|test|build|all]" >&2
    exit 2
    ;;
esac
printf '\nverify: all checks passed\n'
