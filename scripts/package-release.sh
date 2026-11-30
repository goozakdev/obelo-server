#!/bin/sh
# Build one release archive (docs/releasing.md).
#
#   usage: scripts/package-release.sh <version> <goos> <goarch> <out-dir>
#
# Writes <out-dir>/obelo_<version>_<goos>_<goarch>.tar.gz holding obelo, LICENSE and
# README.md. Run from the repository root. <version> has no leading "v".
#
# The plugins, the web bundle and the `go run` helpers (checksigned, fetchpayload)
# are built for the HOST: a `go run` under a foreign GOOS/GOARCH makes a binary the
# host cannot execute. GOOS/GOARCH reach only the final server `go build`, through
# the Makefile's GOBUILD_ENV. The plugin and web steps do not depend on the target,
# so a caller packaging several targets can set PACKAGE_SKIP_PREBUILD=1 after the
# first one.
set -eu

if [ $# -ne 4 ]; then
  echo "usage: $0 <version> <goos> <goarch> <out-dir>" >&2
  exit 2
fi
version=$1
goos=$2
goarch=$3
out_dir=$4

name=obelo_${version}_${goos}_${goarch}
mkdir -p "$out_dir"
out_dir=$(cd "$out_dir" && pwd)
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT INT TERM
mkdir "$stage/$name"

if [ -z "${PACKAGE_SKIP_PREBUILD:-}" ]; then
  make plugins check-bundled-signatures web
fi

make go-build \
  TAGS=tailscale \
  VERSION="$version" \
  BIN="$stage/$name/obelo" \
  GOBUILD_ENV="CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch"

if [ "$goos" = darwin ]; then
  scripts/sign-darwin.sh "$stage/$name/obelo"
fi

cp LICENSE README.md "$stage/$name/"
tar -C "$stage" -czf "$out_dir/$name.tar.gz" "$name"
echo "wrote $out_dir/$name.tar.gz"
