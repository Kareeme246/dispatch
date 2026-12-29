#!/bin/sh
set -eu

ask() {
  printf '%s' "$1" >&2
  IFS= read -r answer || answer=""
}

case "$1" in
  github)
    echo "GitHub access for sandboxed agents." >&2
    echo "Create a fine-grained token for only the repositories you dispatch to:" >&2
    echo "  https://github.com/settings/personal-access-tokens/new" >&2
    echo "It needs read and write access to contents, pull requests and issues, and read access to checks and actions." >&2
    echo "An agent can use everything the token reaches." >&2
    ask "Press Enter to type the token, or type gh to use your gh login, which reaches all your repositories: "
    if [ "$answer" = gh ]; then
      sbx secret set github --command 'gh auth token' --refresh on-demand
    else
      sbx secret set github
    fi
    ;;
  anthropic)
    ask "Press Enter to type an Anthropic API key, or type login to use a Claude subscription: "
    if [ "$answer" = login ]; then
      name=dsp-setup-login
      sbx rm --force "$name" >/dev/null 2>&1 || true
      trap 'sbx rm --force "$name" >/dev/null 2>&1 || true' EXIT INT TERM
      echo "Type /login in Claude, finish in the browser, then type /exit." >&2
      sbx create --name "$name" --skills=off --static-mcp none claude
      sbx run --name "$name"
    else
      sbx secret set anthropic
    fi
    ;;
  openai)
    ask "Press Enter to type an OpenAI API key, or type login to use a ChatGPT subscription: "
    if [ "$answer" = login ]; then
      sbx secret set openai --oauth
    else
      sbx secret set openai
    fi
    ;;
  google) sbx secret set google ;;
  *) echo "unknown credential $1" >&2; exit 2 ;;
esac
