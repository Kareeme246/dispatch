#!/bin/sh
set -eu

if openshell provider profile export "$1" >/dev/null 2>&1; then
  openshell provider profile update --file "$2" "$1"
else
  openshell provider profile import --file "$2"
fi
