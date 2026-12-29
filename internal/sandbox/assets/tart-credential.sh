#!/bin/sh
set -eu

secret="$1"
service="dispatch-tart-${secret}"
value=""

read_secret() {
  if [ -t 0 ]; then
    trap 'stty echo' EXIT INT TERM
    stty -echo
  fi
  printf '%s: ' "$1" >&2
  IFS= read -r value || value=""
  if [ -t 0 ]; then
    stty echo
    trap - EXIT INT TERM
    printf '\n' >&2
  fi
  if [ -z "$value" ]; then
    echo "tart-credential: empty value" >&2
    exit 1
  fi
}

case "$secret" in
  github)
    printf 'Choose how Tart macOS VMs authenticate to GitHub:\n' >&2
    printf '  1. Fine-grained personal access token (recommended, scoped to selected repos)\n' >&2
    printf '  2. Current gh CLI token (has full reach of your gh login)\n' >&2
    printf 'Choice [1]: ' >&2
    IFS= read -r choice || choice=""
    case "${choice:-1}" in
      2)
        value="$(gh auth token)"
        if [ -z "$value" ]; then
          echo "tart-credential: gh auth token returned empty" >&2
          exit 1
        fi
        ;;
      *)
        read_secret 'Fine-grained GitHub token'
        ;;
    esac
    ;;
  claude)
    read_secret 'Anthropic API key or Claude OAuth token (claude setup-token)'
    ;;
  codex)
    read_secret 'OpenAI API key'
    ;;
  agy)
    read_secret 'Gemini API key'
    ;;
  *)
    echo "tart-credential: unknown secret $secret" >&2
    exit 2
    ;;
esac

hex="$(printf '%s' "$value" | od -An -tx1 | tr -d ' \t\n')"
printf 'add-generic-password -U -a dispatch -s %s -X %s\n' "$service" "$hex" | security -i
printf 'Stored %s in macOS Keychain (%s)\n' "$secret" "$service" >&2
