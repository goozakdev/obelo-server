#!/bin/sh
# Build one release archive (docs/releasing.md).
#
#   usage: scripts/package-release.sh <version> <goos> <goarch> <out-dir>
#
# Writes <out-dir>/obelo_<version>_<goos>_<goarch>.tar.gz holding obelo, LICENSE and
# README.md. Run from the repository root. <version> has no leading "v".
#
# For goos=windows the archive is a .zip holding obelo.exe, LICENSE, README.md and the
# ffmpeg bundle (ffmpeg.exe, ffprobe.exe, FFMPEG-LICENSE.txt, FFMPEG-SOURCE.txt).
# PACKAGE_FFMPEG_ZIP must name the BtbN win64 gpl zip (pinned in release.yml); the
# script fails without it. ffplay is not extracted.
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

if [ "$goos" = windows ]; then
  if [ -z "${PACKAGE_FFMPEG_ZIP:-}" ] || [ ! -f "$PACKAGE_FFMPEG_ZIP" ]; then
    echo "package-release: windows needs PACKAGE_FFMPEG_ZIP set to the ffmpeg win64 zip" >&2
    exit 2
  fi
  PACKAGE_FFMPEG_ZIP=$(cd "$(dirname "$PACKAGE_FFMPEG_ZIP")" && pwd)/$(basename "$PACKAGE_FFMPEG_ZIP")
  bin_name=obelo.exe
else
  bin_name=obelo
fi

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
  BIN="$stage/$name/$bin_name" \
  GOBUILD_ENV="CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch"

if [ "$goos" = darwin ]; then
  scripts/sign-darwin.sh "$stage/$name/obelo"
fi

cp LICENSE README.md "$stage/$name/"

if [ "$goos" = windows ]; then
  # The zip's single top folder is named after the BtbN release; read it rather than
  # hard-code it so a pin bump does not break this.
  top=$(unzip -Z1 "$PACKAGE_FFMPEG_ZIP" | head -n 1 | cut -d/ -f1)
  unzip -j -q "$PACKAGE_FFMPEG_ZIP" "$top/bin/ffmpeg.exe" "$top/bin/ffprobe.exe" -d "$stage/$name"
  unzip -p "$PACKAGE_FFMPEG_ZIP" "$top/LICENSE.txt" > "$stage/$name/FFMPEG-LICENSE.txt"
  cat > "$stage/$name/FFMPEG-SOURCE.txt" <<'SRC'
ffmpeg.exe and ffprobe.exe in this archive are unmodified FFmpeg n9.0.2 builds
(win64, GPL variant) made by the BtbN/FFmpeg-Builds project. FFmpeg is licensed under
the GPL; the license text is in FFMPEG-LICENSE.txt. Obelo runs them as separate
programs.

Corresponding source:
  FFmpeg              commit 2a571b606854520cf89804d8030c8b328e621689
                      https://github.com/FFmpeg/FFmpeg/commit/2a571b606854520cf89804d8030c8b328e621689
  BtbN build scripts  commit 6c9aec5fc9a72ec3abedd1fa84db141fa18cf52b
                      (tag autobuild-2026-09-30-13-08)
                      https://github.com/BtbN/FFmpeg-Builds/commit/6c9aec5fc9a72ec3abedd1fa84db141fa18cf52b

Both source trees are also attached as tarballs, next to the original binary zip, to
the project release "ci-ffmpeg-n9.0.2-win64":
  https://github.com/goozakdev/obelo-server/releases/tag/ci-ffmpeg-n9.0.2-win64
SRC
  (cd "$stage" && zip -q -r "$out_dir/$name.zip" "$name")
  echo "wrote $out_dir/$name.zip"
else
  tar -C "$stage" -czf "$out_dir/$name.tar.gz" "$name"
  echo "wrote $out_dir/$name.tar.gz"
fi
