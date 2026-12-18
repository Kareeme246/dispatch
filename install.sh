#!/usr/bin/env sh
set -eu

REPO="Kareeme246/dispatch"
INSTALL_DIR="${DISPATCH_INSTALL_DIR:-$HOME/.local/bin}"

IS_TTY=0
if [ -t 2 ]; then
  IS_TTY=1
fi

step() {
  printf "\n%s\n" "$1" >&2
}

run_with_spinner() {
  label="$1"
  shift
  if [ "$IS_TTY" -eq 0 ]; then
    printf "%s\n" "$label" >&2
    "$@"
    return $?
  fi
  "$@" &
  cmd_pid=$!
  frames='|/-\'
  i=0
  while kill -0 "$cmd_pid" 2>/dev/null; do
    idx=$((i % 4 + 1))
    ch=$(printf "%s" "$frames" | cut -c "$idx")
    printf "\r  %s %s" "$ch" "$label" >&2
    i=$((i + 1))
    sleep 0.1
  done
  wait "$cmd_pid"
  status=$?
  printf "\r\033[K" >&2
  return $status
}

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"

case "$OS" in
  darwin|linux) ;;
  *) echo "Unsupported OS: $OS" >&2; exit 1 ;;
esac

case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "Unsupported architecture: $ARCH" >&2; exit 1 ;;
esac

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

VERSION="${DISPATCH_VERSION:-}"
if [ -z "$VERSION" ]; then
  step "[1/5] Resolving latest dispatch release..."
  run_with_spinner "Fetching release metadata from GitHub..." \
    curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" -o "$TMP_DIR/release.json"
  VERSION="$(sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' "$TMP_DIR/release.json" | head -n 1)"
else
  step "[1/5] Using requested version $VERSION"
fi

if [ -z "$VERSION" ]; then
  echo "Could not resolve latest release version; install from source with: go install -v github.com/$REPO/cmd/dispatch@latest" >&2
  exit 1
fi

VER_NUM="${VERSION#v}"
ARCHIVE="dispatch_${VER_NUM}_${OS}_${ARCH}.tar.gz"
BASE_URL="https://github.com/$REPO/releases/download/$VERSION"

step "[2/5] Downloading $ARCHIVE ($VERSION)..."
if [ "$IS_TTY" -eq 1 ]; then
  curl -fL --progress-bar "$BASE_URL/$ARCHIVE" -o "$TMP_DIR/$ARCHIVE"
else
  curl -fsSL "$BASE_URL/$ARCHIVE" -o "$TMP_DIR/$ARCHIVE"
fi
run_with_spinner "Fetching checksums.txt..." \
  curl -fsSL "$BASE_URL/checksums.txt" -o "$TMP_DIR/checksums.txt"

step "[3/5] Verifying SHA-256 checksum..."
if command -v sha256sum >/dev/null 2>&1; then
  run_with_spinner "Verifying archive integrity..." sh -c "cd '$TMP_DIR' && grep ' $ARCHIVE\$' checksums.txt | sha256sum -c - >/dev/null"
elif command -v shasum >/dev/null 2>&1; then
  run_with_spinner "Verifying archive integrity..." sh -c "cd '$TMP_DIR' && grep ' $ARCHIVE\$' checksums.txt | shasum -a 256 -c - >/dev/null"
fi

step "[4/5] Extracting and installing to $INSTALL_DIR/dispatch..."
run_with_spinner "Extracting binary..." tar -xzf "$TMP_DIR/$ARCHIVE" -C "$TMP_DIR"
mkdir -p "$INSTALL_DIR"
install -m 0755 "$TMP_DIR/dispatch" "$INSTALL_DIR/dispatch"

printf "\nInstalled dispatch %s to %s/dispatch\n" "$VERSION" "$INSTALL_DIR" >&2

if [ "${DISPATCH_SKIP_AGENT_SETUP:-0}" = "1" ]; then
  step "[5/5] Skipping coding agent setup (DISPATCH_SKIP_AGENT_SETUP=1)"
else
  step "[5/5] Teaching your coding agents (Claude Code, Codex, Antigravity, ...) to use dispatch..."
  if ! "$INSTALL_DIR/dispatch" skill setup >&2; then
    printf "Agent setup did not finish; run 'dispatch skill setup' to retry.\n" >&2
  fi
fi
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *) printf "Note: add %s to your PATH (e.g. export PATH=\"%s:\$PATH\")\n" "$INSTALL_DIR" "$INSTALL_DIR" >&2 ;;
esac
printf "Run 'dispatch' to start onboarding and open the TUI.\n" >&2
