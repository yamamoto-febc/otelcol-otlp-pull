#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
sh "$root/scripts/release-builder.sh" v0.2.3 > "$tmp"
count=$(grep -Fxc '  - gomod: github.com/yamamoto-febc/otelcol-otlp-pull v0.2.3' "$tmp")
test "$count" -eq 2
if grep -q '^replaces:' "$tmp"; then
  echo "Release configuration contains a local replacement" >&2
  exit 1
fi
if sh "$root/scripts/release-builder.sh" main > /dev/null 2>&1; then
  echo "Release configuration accepted a non-release version" >&2
  exit 1
fi
