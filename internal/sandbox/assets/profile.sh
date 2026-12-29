#!/bin/sh
set -eu

if known="$(openshell provider profile export "$1" 2>/dev/null)"; then
  version="$(printf '%s\n' "$known" | sed -n 's/^resource_version: *\([0-9][0-9]*\)$/\1/p')"
  { echo "resource_version: $version"; cat "$2"; } >"$2.new"
  mv "$2.new" "$2"
  openshell provider profile update --file "$2" "$1"
else
  openshell provider profile import --file "$2"
fi
