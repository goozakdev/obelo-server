#!/bin/sh
# Build Linux .deb and .rpm packages for one architecture using nfpm.
#
#   usage: scripts/package-linux-pkgs.sh <version> <arch> <binary-path> <out-dir>
#
# Writes:
#   <out-dir>/obelo_<version>_linux_<arch>.deb
#   <out-dir>/obelo_<version>_linux_<arch>.rpm
#
# <version> has no leading "v". <arch> must be amd64 or arm64.
# Override the nfpm executable with NFPM=/path/to/nfpm.
set -eu

if [ $# -ne 4 ]; then
  echo "usage: $0 <version> <arch> <binary-path> <out-dir>" >&2
  exit 2
fi

version=$1
arch=$2
binary_path=$3
out_dir=$4

if [ -z "$version" ]; then
  echo "package-linux-pkgs: version must not be empty" >&2
  exit 2
fi

case "$arch" in
  amd64|arm64) ;;
  *)
    echo "package-linux-pkgs: unsupported arch '$arch' (expected amd64 or arm64)" >&2
    exit 2
    ;;
esac

if [ ! -f "$binary_path" ]; then
  echo "package-linux-pkgs: binary not found: $binary_path" >&2
  exit 2
fi

NFPM=${NFPM:-nfpm}
if ! command -v "$NFPM" >/dev/null 2>&1; then
  echo "package-linux-pkgs: nfpm not found (set NFPM or install nfpm)" >&2
  exit 1
fi

binary_path=$(cd "$(dirname "$binary_path")" && pwd)/$(basename "$binary_path")
mkdir -p "$out_dir"
out_dir=$(cd "$out_dir" && pwd)

script_dir=$(cd "$(dirname "$0")" && pwd)
repo_root=$(cd "$script_dir/.." && pwd)
cd "$repo_root"

deb_target="$out_dir/obelo_${version}_linux_${arch}.deb"
rpm_target="$out_dir/obelo_${version}_linux_${arch}.rpm"

VERSION="$version" ARCH="$arch" BINARY_PATH="$binary_path" \
  "$NFPM" package --config packaging/linux/nfpm.yaml --packager deb --target "$deb_target"
echo "wrote $deb_target"

VERSION="$version" ARCH="$arch" BINARY_PATH="$binary_path" \
  "$NFPM" package --config packaging/linux/nfpm.yaml --packager rpm --target "$rpm_target"
echo "wrote $rpm_target"
