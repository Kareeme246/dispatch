#!/bin/sh
set -eu

secret="$1"
service="dispatch-tart-${secret}"

read_secret() {
  prompt="$1"
  printf '%s: ' "$prompt" >&2
  stty -echo
  IFS= read -r val || val=""
  stty echo
  printf '\n' >&2
  if [ -z "$val" ]; then
    echo "tart-credential: empty value" >&2
    exit 1
  fi
  printf '%s' "$val"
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
        value="$(read_secret 'Fine-grained GitHub token')"
        ;;
    esac
    ;;
  claude)
    value="$(read_secret 'Anthropic API key or Claude OAuth token (claude setup-token)')"
    ;;
  codex)
    value="$(read_secret 'OpenAI API key')"
    ;;
  agy)
    value="$(read_secret 'Gemini API key')"
    ;;
  *)
    echo "tart-credential: unknown secret $secret" >&2
    exit 2
    ;;
esac

security add-generic-password -U -a dispatch -s "$service" -w "$value"
printf 'Stored %s in macOS Keychain (%s)\n' "$secret" "$service" >&2
