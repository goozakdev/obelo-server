#!/bin/sh
# Render packaging/homebrew/obelo.rb.tmpl into a Homebrew formula file or stdout.
#
#   usage: scripts/render-homebrew-formula.sh <version> <arm64-sha256> <amd64-sha256> [out-path]
#
# <version> may optionally start with a leading "v" (which is stripped).
# <arm64-sha256> and <amd64-sha256> must each be a 64-character hexadecimal SHA-256 digest.
# When [out-path] is provided, writes atomically to [out-path]; when omitted, writes to stdout.
# Fails if any {{...}} placeholders remain.
set -eu

if [ $# -lt 3 ] || [ $# -gt 4 ]; then
  echo "usage: $0 <version> <arm64-sha256> <amd64-sha256> [out-path]" >&2
  exit 2
fi

raw_version=$1
raw_sha256_arm64=$2
raw_sha256_amd64=$3
has_out_file=0
out_file=""
if [ $# -eq 4 ]; then
  has_out_file=1
  out_file=$4
fi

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

validate_sha256() {
  label=$1
  raw=$2
  norm=$(printf '%s' "$raw" | tr 'A-F' 'a-f')
  case "$norm" in
    '' | *[!0-9a-f]*)
      echo "render-homebrew-formula: invalid ${label} sha256 (must be 64 hex chars): $raw" >&2
      exit 2
      ;;
  esac
  if [ "${#norm}" -ne 64 ]; then
    echo "render-homebrew-formula: invalid ${label} sha256 length (${#norm}, expected 64): $raw" >&2
    exit 2
  fi
  printf '%s' "$norm"
}

sha256_arm64=$(validate_sha256 arm64 "$raw_sha256_arm64")
sha256_amd64=$(validate_sha256 amd64 "$raw_sha256_amd64")

if [ "$has_out_file" -eq 1 ] && [ -z "$out_file" ]; then
  echo "render-homebrew-formula: out-path must not be empty" >&2
  exit 2
fi

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
template="$script_dir/../packaging/homebrew/obelo.rb.tmpl"
if [ ! -f "$template" ]; then
  echo "render-homebrew-formula: template not found: $template" >&2
  exit 1
fi

if [ "$has_out_file" -eq 1 ]; then
  out_dir=$(dirname -- "$out_file")
  mkdir -p -- "$out_dir"
  tmp=$(mktemp "$out_dir/.obelo.rb.tmp.XXXXXX")
else
  tmp=$(mktemp "${TMPDIR:-/tmp}/.obelo.rb.tmp.XXXXXX")
fi
trap 'rm -f -- "$tmp"' EXIT INT TERM

sed \
  -e "s|{{VERSION}}|$version|g" \
  -e "s|{{SHA256_ARM64}}|$sha256_arm64|g" \
  -e "s|{{SHA256_AMD64}}|$sha256_amd64|g" \
  "$template" > "$tmp"

if grep -q '{{[^}]*}}' "$tmp" || grep -q '{{' "$tmp" || grep -q '}}' "$tmp"; then
  echo "render-homebrew-formula: unreplaced template token remains in rendered output" >&2
  exit 1
fi

if [ "$has_out_file" -eq 1 ]; then
  chmod 644 "$tmp"
  mv -f -- "$tmp" "$out_file"
  trap - EXIT INT TERM
else
  cat -- "$tmp"
fi
