#!/bin/sh
set -eu

ask() {
  printf '%s [y/N] ' "$1" >&2
  IFS= read -r answer || answer=""
  [ "$answer" = y ] || [ "$answer" = Y ]
}

if [ "$1" = network ]; then
  echo "Sandboxes need a network policy that allows only named hosts." >&2
  if ask "Run 'sbx policy init balanced'? It applies to all your Docker sandboxes."; then
    sbx policy init balanced
  fi
  exit 0
fi

for key in browser.enabled claude.chrome clipboard.imagePaste clipboard.textCopy; do
  if [ "$(sbx settings get "$key")" != false ]; then
    if ask "$key lets sandboxes use this machine. Turn it off for all your Docker sandboxes?"; then
      sbx settings set "$key" false
    fi
  fi
done
if [ -n "$(sbx settings get ssh.agentSocketPath)" ]; then
  if ask "ssh.agentSocketPath lets sandboxes use your ssh keys. Remove it?"; then
    sbx settings unset ssh.agentSocketPath
  fi
fi
