#!/bin/sh
set -eu

provider="$1"
replaced=""

secret() {
  if [ -t 0 ]; then
    trap 'stty echo' EXIT INT TERM
    stty -echo
  fi
  printf '%s' "$1" >&2
  IFS= read -r value || value=""
  if [ -t 0 ]; then
    stty echo
    trap - EXIT INT TERM
    printf '\n' >&2
  fi
  if [ -z "$value" ]; then
    echo "nothing was entered; the credential was not changed" >&2
    exit 1
  fi
}

case "$provider" in
  dispatch-github)
    key=GITHUB_TOKEN
    echo "GitHub access for sandboxed agents." >&2
    echo "Create a fine-grained token for only the repositories you dispatch to:" >&2
    echo "  https://github.com/settings/personal-access-tokens/new" >&2
    echo "It needs read and write access to contents, pull requests and issues, and read access to checks and actions." >&2
    echo "An agent can use everything the token reaches." >&2
    echo "Type gh to use your gh login instead; it reaches all your repositories." >&2
    secret "Token (hidden), or gh: "
    if [ "$value" = gh ]; then
      value="$(gh auth token)"
    fi
    ;;
  dispatch-claude)
    echo "Claude access for sandboxed agents: an API key, or the token that claude setup-token prints." >&2
    secret "Token or API key (hidden): "
    case "$value" in
      sk-ant-oat*) key=CLAUDE_CODE_OAUTH_TOKEN replaced=ANTHROPIC_API_KEY ;;
      *) key=ANTHROPIC_API_KEY replaced=CLAUDE_CODE_OAUTH_TOKEN ;;
    esac
    ;;
  dispatch-codex)
    key=OPENAI_API_KEY
    secret "OpenAI API key for Codex (hidden): "
    ;;
  dispatch-gemini)
    key=GEMINI_API_KEY
    secret "Gemini API key for Antigravity (hidden): "
    ;;
  *) echo "unknown credential $provider" >&2; exit 2 ;;
esac

export "$key=$value"
if openshell provider list --names --page-size 1000 | grep -qx "$provider"; then
  openshell provider update "$provider" --credential "$key" ${replaced:+--credential "$replaced="}
else
  openshell provider create --name "$provider" --type "$provider" --credential "$key"
fi
