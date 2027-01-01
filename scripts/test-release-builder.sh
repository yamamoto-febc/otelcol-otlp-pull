#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
tmp=$(mktemp)
fixture=$(mktemp -d)
trap 'rm -f "$tmp"; rm -rf "$fixture"' EXIT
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
mkdir "$fixture/scripts"
cp "$root/scripts/release-builder.sh" "$fixture/scripts/"
awk '
  /- gomod: github.com\/yamamoto-febc\/otelcol-otlp-pull / { $0 = $0 " # local module" }
  { print }
' "$root/builder.yaml" > "$fixture/builder.yaml"
sh "$fixture/scripts/release-builder.sh" v0.2.3 > "$tmp"
test "$(grep -Fc 'v0.2.3 # local module' "$tmp")" -eq 2
printf '  - unexpected => ./other\n' >> "$fixture/builder.yaml"
if sh "$fixture/scripts/release-builder.sh" v0.2.3 > /dev/null 2> "$tmp"; then
  echo "Release configuration accepted an unexpected replacement" >&2
  exit 1
fi
grep -q 'Unexpected builder.yaml' "$tmp"
