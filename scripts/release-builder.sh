#!/bin/sh
set -eu

if [ "$#" -ne 1 ] || ! printf '%s\n' "$1" | grep -Eq '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'; then
  echo "Usage: $0 vMAJOR.MINOR.PATCH" >&2
  exit 1
fi

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
# The checkout uses a local replacement. Remove it for a published module build.
if ! awk -v version="$1" '
  BEGIN { module = "github.com/yamamoto-febc/otelcol-otlp-pull" }
  /^replaces:/ { replacing = 1; next }
  replacing && /^  - github\.com\/yamamoto-febc\/otelcol-otlp-pull => \.\.$/ {
    replacements++; next
  }
  replacing && /^[[:space:]]*$/ { next }
  replacing && /^[[:space:]]/ { exit 1 }
  replacing { replacing = 0 }
  $1 == "-" && $2 == "gomod:" && $3 == module {
    if ($4 !~ /^v[0-9]+\.[0-9]+\.[0-9]+$/ || (NF > 4 && $5 !~ /^#/)) exit 1
    sub(/[[:space:]]+v[0-9]+\.[0-9]+\.[0-9]+/, " " version)
    print
    components++
    next
  }
  { print }
  END {
    if (components != 2 || replacements != 1) {
      exit 1
    }
  }
' "$root/builder.yaml"; then
  echo "Unexpected builder.yaml module or replacement layout" >&2
  exit 1
fi
