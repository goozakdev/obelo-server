#!/bin/sh
# Build one release archive (docs/releasing.md).
#
#   usage: scripts/package-release.sh <version> <goos> <goarch> <out-dir>
#
# Writes <out-dir>/obelo_<version>_<goos>_<goarch>.tar.gz holding obelo, LICENSE and
# README.md. Run from the repository root. <version> has no leading "v".
#
# For goos=darwin (goarch=arm64 or amd64) the archive also holds ffmpeg, ffprobe,
# FFMPEG-LICENSE.txt, FFMPEG-VERSIONS.txt and FFMPEG-SOURCE.txt. PACKAGE_FFMPEG_DARWIN_DIR
# must name a directory with the Martin Riedl macOS 9.0.2 inputs pinned in release.yml
# (martin-riedl-9.0.2-macos-<goarch>-{ffmpeg.zip,ffprobe.zip,versions.txt} and
# ffmpeg-9.0.2.tar.xz); the script fails without them. obelo, ffmpeg and ffprobe are
# then passed to scripts/sign-darwin.sh together.
#
# For goos=windows (goarch=amd64 or arm64) the archive is a .zip holding obelo.exe,
# LICENSE, README.md and the ffmpeg bundle (ffmpeg.exe, ffprobe.exe, FFMPEG-LICENSE.txt,
# FFMPEG-SOURCE.txt). PACKAGE_FFMPEG_ZIP (or PACKAGE_FFMPEG_WIN_ARM64_ZIP for arm64,
# falling back to PACKAGE_FFMPEG_ZIP) must name the BtbN GPL zip (pinned in release.yml);
# the script fails without it. ffplay is not extracted.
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
  case "$goarch" in
    amd64)
      win_ffmpeg_zip=${PACKAGE_FFMPEG_ZIP:-}
      win_btbn_variant=win64
      win_mirror_tag=ci-ffmpeg-n9.0.2-win64
      ;;
    arm64)
      win_ffmpeg_zip=${PACKAGE_FFMPEG_WIN_ARM64_ZIP:-${PACKAGE_FFMPEG_ZIP:-}}
      win_btbn_variant=winarm64
      win_mirror_tag=ci-ffmpeg-n9.0.2-winarm64
      ;;
    *)
      echo "package-release: unsupported windows arch '$goarch' (expected amd64 or arm64)" >&2
      exit 2
      ;;
  esac
  if [ -z "$win_ffmpeg_zip" ] || [ ! -f "$win_ffmpeg_zip" ]; then
    echo "package-release: windows/$goarch needs PACKAGE_FFMPEG_ZIP (or PACKAGE_FFMPEG_WIN_ARM64_ZIP for arm64) set to the ffmpeg $win_btbn_variant zip" >&2
    exit 2
  fi
  win_ffmpeg_zip=$(cd "$(dirname "$win_ffmpeg_zip")" && pwd)/$(basename "$win_ffmpeg_zip")
  bin_name=obelo.exe
elif [ "$goos" = darwin ]; then
  case "$goarch" in
    arm64)
      mac_build_id=1789931890_9.0.2
      mac_mirror_tag=ci-ffmpeg-9.0.2-macos-arm64
      ;;
    amd64)
      mac_build_id=1789931006_9.0.2
      mac_mirror_tag=ci-ffmpeg-9.0.2-macos-amd64
      ;;
    *)
      echo "package-release: unsupported darwin arch '$goarch' (expected arm64 or amd64)" >&2
      exit 2
      ;;
  esac
  if [ -z "${PACKAGE_FFMPEG_DARWIN_DIR:-}" ] || [ ! -d "$PACKAGE_FFMPEG_DARWIN_DIR" ]; then
    echo "package-release: darwin needs PACKAGE_FFMPEG_DARWIN_DIR set to the ffmpeg macOS inputs directory" >&2
    exit 2
  fi
  PACKAGE_FFMPEG_DARWIN_DIR=$(cd "$PACKAGE_FFMPEG_DARWIN_DIR" && pwd)
  for f in "martin-riedl-9.0.2-macos-${goarch}-ffmpeg.zip" "martin-riedl-9.0.2-macos-${goarch}-ffprobe.zip" \
           "martin-riedl-9.0.2-macos-${goarch}-versions.txt" ffmpeg-9.0.2.tar.xz; do
    if [ ! -f "$PACKAGE_FFMPEG_DARWIN_DIR/$f" ]; then
      echo "package-release: darwin/$goarch: $PACKAGE_FFMPEG_DARWIN_DIR is missing $f" >&2
      exit 2
    fi
  done
  bin_name=obelo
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

cp LICENSE README.md "$stage/$name/"

if [ "$goos" = darwin ]; then
  d=$PACKAGE_FFMPEG_DARWIN_DIR
  unzip -j -q "$d/martin-riedl-9.0.2-macos-${goarch}-ffmpeg.zip" ffmpeg -d "$stage/$name"
  unzip -j -q "$d/martin-riedl-9.0.2-macos-${goarch}-ffprobe.zip" ffprobe -d "$stage/$name"
  chmod 755 "$stage/$name/ffmpeg" "$stage/$name/ffprobe"
  tar -xJOf "$d/ffmpeg-9.0.2.tar.xz" ffmpeg-9.0.2/COPYING.GPLv3 > "$stage/$name/FFMPEG-LICENSE.txt"
  cp "$d/martin-riedl-9.0.2-macos-${goarch}-versions.txt" "$stage/$name/FFMPEG-VERSIONS.txt"
  cat > "$stage/$name/FFMPEG-SOURCE.txt" <<SRC
ffmpeg and ffprobe in this archive are unmodified FFmpeg 9.0.2 builds (macOS ${goarch},
static, GPL v3: --enable-gpl --enable-version3) made by Martin Riedl's build server.
FFmpeg is licensed under the GPL; the license text is in FFMPEG-LICENSE.txt. Obelo
runs them as separate programs. The libraries linked in, with their versions, are
listed in FFMPEG-VERSIONS.txt. If this archive was signed, ffmpeg and ffprobe carry
Obelo's signature instead of the builder's; the code is otherwise unchanged.

Corresponding source:
  Build               https://ffmpeg.martin-riedl.de/info/detail/macos/${goarch}/${mac_build_id}
  FFmpeg 9.0.2        https://ffmpeg.org/releases/ffmpeg-9.0.2.tar.xz
  Build script        https://git.martin-riedl.de/ffmpeg/build-script
                      commit 6a611e19870e197bc37c6e4c7fccddebd3715466 (Apache-2.0),
                      which pins every library listed in FFMPEG-VERSIONS.txt

The original build zips, the FFmpeg source tarball and a snapshot of the build script
are also attached to the project release "${mac_mirror_tag}":
  https://github.com/goozakdev/obelo-server/releases/tag/${mac_mirror_tag}
SRC
  scripts/sign-darwin.sh "$stage/$name/obelo" "$stage/$name/ffmpeg" "$stage/$name/ffprobe"
fi

if [ "$goos" = windows ]; then
  # The zip's single top folder is named after the BtbN release; read it rather than
  # hard-code it so a pin bump does not break this.
  top=$(unzip -Z1 "$win_ffmpeg_zip" | head -n 1 | cut -d/ -f1)
  unzip -j -q "$win_ffmpeg_zip" "$top/bin/ffmpeg.exe" "$top/bin/ffprobe.exe" -d "$stage/$name"
  unzip -p "$win_ffmpeg_zip" "$top/LICENSE.txt" > "$stage/$name/FFMPEG-LICENSE.txt"
  cat > "$stage/$name/FFMPEG-SOURCE.txt" <<SRC
ffmpeg.exe and ffprobe.exe in this archive are unmodified FFmpeg n9.0.2 builds
(${win_btbn_variant}, GPL variant) made by the BtbN/FFmpeg-Builds project. FFmpeg is licensed under
the GPL; the license text is in FFMPEG-LICENSE.txt. Obelo runs them as separate
programs.

Corresponding source:
  FFmpeg              commit 2a571b606854520cf89804d8030c8b328e621689
                      https://github.com/FFmpeg/FFmpeg/commit/2a571b606854520cf89804d8030c8b328e621689
  BtbN build scripts  commit 6c9aec5fc9a72ec3abedd1fa84db141fa18cf52b
                      (tag autobuild-2026-09-30-13-08)
                      https://github.com/BtbN/FFmpeg-Builds/commit/6c9aec5fc9a72ec3abedd1fa84db141fa18cf52b

Both source trees are also attached as tarballs, next to the original binary zip, to
the project release "${win_mirror_tag}":
  https://github.com/goozakdev/obelo-server/releases/tag/${win_mirror_tag}
SRC
  (cd "$stage" && zip -q -r "$out_dir/$name.zip" "$name")
  echo "wrote $out_dir/$name.zip"
else
  tar -C "$stage" -czf "$out_dir/$name.tar.gz" "$name"
  echo "wrote $out_dir/$name.tar.gz"
fi
