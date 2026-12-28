#!/bin/sh
# Render packaging/homebrew/obelo.rb.tmpl into a Homebrew formula file.
#
#   usage: scripts/render-homebrew-formula.sh <version> <sha256> <out-file>
#
# <version> may optionally start with a leading "v" (which is stripped).
# <sha256> must be a 64-character hexadecimal SHA-256 digest.
# Writes <out-file> atomically and fails if any {{...}} placeholders remain.
set -eu

if [ $# -ne 3 ]; then
  echo "usage: $0 <version> <sha256> <out-file>" >&2
  exit 2
fi

raw_version=$1
raw_sha256=$2
out_file=$3

# Strip an optional leading "v" (e.g. "v0.2.0" -> "0.2.0").
version=${raw_version#v}

case "$version" in
  '' | [!0-9]* | *[!0-9A-Za-z.-]*)
    echo "render-homebrew-formula: invalid version: $raw_version" >&2
    exit 2
    ;;
  *.*)
    ;;
  *)
    echo "render-homebrew-formula: invalid version (expected semver like 0.2.0): $raw_version" >&2
    exit 2
    ;;
esac

# Normalize hex digits to lowercase and validate exact 64-character SHA-256.
sha256=$(printf '%s' "$raw_sha256" | tr 'A-F' 'a-f')
case "$sha256" in
  '' | *[!0-9a-f]*)
    echo "render-homebrew-formula: invalid sha256 (must be 64 hex chars): $raw_sha256" >&2
    exit 2
    ;;
esac
if [ "${#sha256}" -ne 64 ]; then
  echo "render-homebrew-formula: invalid sha256 length (${#sha256}, expected 64): $raw_sha256" >&2
  exit 2
fi

if [ -z "$out_file" ]; then
  echo "render-homebrew-formula: out-file must not be empty" >&2
  exit 2
fi

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
template="$script_dir/../packaging/homebrew/obelo.rb.tmpl"
if [ ! -f "$template" ]; then
  echo "render-homebrew-formula: template not found: $template" >&2
  exit 1
fi

out_dir=$(dirname -- "$out_file")
mkdir -p -- "$out_dir"

tmp=$(mktemp "$out_dir/.obelo.rb.tmp.XXXXXX")
trap 'rm -f -- "$tmp"' EXIT INT TERM

sed \
  -e "s|{{VERSION}}|$version|g" \
  -e "s|{{SHA256}}|$sha256|g" \
  "$template" > "$tmp"

if grep -q '{{[^}]*}}' "$tmp" || grep -q '{{' "$tmp" || grep -q '}}' "$tmp"; then
  echo "render-homebrew-formula: unreplaced template token remains in rendered output" >&2
  exit 1
fi

chmod 644 "$tmp"
mv -f -- "$tmp" "$out_file"
trap - EXIT INT TERM
