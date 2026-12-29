#!/bin/sh
set -eu

agent="$1"
kit="$2"
image="$3"
hosts="$4"
install="$5"
name="dsp-setup-$agent"

sbx rm --force "$name" >/dev/null 2>&1 || true
trap 'sbx rm --force "$name" >/dev/null 2>&1 || true' EXIT INT TERM
sbx create --name "$name" --skills=off --static-mcp none "$kit"
sbx policy allow network --sandbox "$name" "$hosts"
sbx exec -i -u root "$name" sh -s "$agent" <"$install"
sbx stop "$name"
sbx template save "$name" "$image"
