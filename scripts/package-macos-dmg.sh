#!/bin/sh
# Build, optionally sign/notarize/staple, and package Obelo Server.app into a macOS .dmg.
#
#   usage: scripts/package-macos-dmg.sh <version> <darwin-archive-or-dir> <out-dir> [arch]
#
# Writes:
#   <out-dir>/obelo_<version>_darwin_<arch>.dmg
#
# <version> has no leading "v" (e.g. 0.2.0 or 0.0.0-dev).
#
# [arch] is optional ("arm64" or "amd64"). Precedence:
#   1. 4th positional argument [arch]
#   2. OBELO_DARWIN_ARCH environment variable
#   3. Auto-detected from <darwin-archive-or-dir> filename (*_darwin_amd64* -> amd64,
#      otherwise arm64)
#
# <darwin-archive-or-dir> may be any of:
#   1. The darwin release tarball produced by scripts/package-release.sh
#      (obelo_<version>_darwin_<arch>.tar.gz), which already holds obelo, ffmpeg,
#      ffprobe, LICENSE, README.md, FFMPEG-LICENSE.txt, FFMPEG-VERSIONS.txt, and
#      FFMPEG-SOURCE.txt.
#   2. A directory already containing those 8 files.
#   3. A bare executable obelo darwin/<arch> binary when PACKAGE_FFMPEG_DARWIN_DIR
#      points to the Martin Riedl FFmpeg 9.0.2 inputs directory (matching
#      scripts/package-release.sh).
#
# Signing and notarization use the exact same 5 Apple secrets as scripts/sign-darwin.sh,
# enforced all-or-none:
#   OBELO_APPLE_P12_BASE64         Developer ID Application certificate + key (.p12), base64
#   OBELO_APPLE_P12_PASSWORD       the .p12 password
#   OBELO_APPLE_API_KEY_P8_BASE64  App Store Connect API key (.p8), base64
#   OBELO_APPLE_API_KEY_ID         that key's ID
#   OBELO_APPLE_API_ISSUER_ID      the App Store Connect issuer ID
#
#   0 of 5 set: skip signing/notarization and emit an unsigned .app/.dmg (exits 0).
#   1-4 of 5 set: exit 1 naming the missing variables.
#   5 of 5 set: create an ephemeral keychain, sign inside-out with hardened runtime,
#               build the .dmg, sign/notarize/staple/verify it, and remove the
#               ephemeral keychain on exit.
#
# Optional environment overrides:
#   OBELO_DARWIN_ARCH              target Go arch ("arm64" or "amd64") when [arch] is omitted
#   OBELO_MACOS_WRAPPER_BIN        prebuilt ObeloServerApp executable (skips swift build)
#   OBELO_BUILD_VERSION            override CFBundleVersion (default: numeric prefix of <version>)
#   CREATE_DMG                     path to create-dmg (default: create-dmg on PATH)
#   OBELO_DMG_TOOL                 force DMG tool: create-dmg or hdiutil
#   OBELO_ALLOW_HDIUTIL_FALLBACK=1 allow unstyled hdiutil DMG when create-dmg is not installed
#   OBELO_CREATE_DMG_SKIP_JENKINS=1 pass --skip-jenkins to create-dmg
#   OBELO_APPLE_SKIP_NOTARIZE=1    TEST ONLY: sign with imported cert (including self-signed)
#                                  and skip Apple timestamping/notarization/stapling.
set -eu

if [ $# -lt 3 ] || [ $# -gt 4 ]; then
  echo "usage: $0 <version> <darwin-archive-or-dir> <out-dir> [arch]" >&2
  exit 2
fi

version=$1
input_path=$2
out_dir=$3

if [ $# -eq 4 ]; then
  arch=$4
elif [ -n "${OBELO_DARWIN_ARCH:-}" ]; then
  arch=$OBELO_DARWIN_ARCH
else
  case "$(basename -- "$input_path")" in
    *_darwin_amd64*)
      arch=amd64
      ;;
    *)
      arch=arm64
      ;;
  esac
fi

case "$arch" in
  arm64)
    swift_arch=arm64
    ;;
  amd64)
    swift_arch=x86_64
    ;;
  *)
    echo "package-macos-dmg: unsupported arch '$arch' (expected arm64 or amd64)" >&2
    exit 2
    ;;
esac

if ! printf '%s\n' "$version" | grep -Eq '^[0-9]+(\.[0-9]+){1,2}(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$'; then
  echo "package-macos-dmg: invalid version '$version' (expected semver without leading 'v', e.g. 0.2.0 or 0.0.0-dev)" >&2
  exit 2
fi

if [ -n "${OBELO_BUILD_VERSION:-}" ]; then
  build_version=$OBELO_BUILD_VERSION
else
  build_version=${version%%[-+]*}
fi

if ! printf '%s\n' "$build_version" | grep -Eq '^[0-9]+(\.[0-9]+){0,2}$'; then
  echo "package-macos-dmg: invalid CFBundleVersion '$build_version' (expected 1-3 numeric components)" >&2
  exit 2
fi

if [ ! -f "$input_path" ] && [ ! -d "$input_path" ]; then
  echo "package-macos-dmg: input not found: $input_path" >&2
  exit 2
fi

if [ -z "$out_dir" ]; then
  echo "package-macos-dmg: out-dir must not be empty" >&2
  exit 2
fi

# Check the 5 Apple signing secrets (all-or-none, matching scripts/sign-darwin.sh).
missing=
set_count=0
for v in OBELO_APPLE_P12_BASE64 OBELO_APPLE_P12_PASSWORD OBELO_APPLE_API_KEY_P8_BASE64 \
         OBELO_APPLE_API_KEY_ID OBELO_APPLE_API_ISSUER_ID; do
  eval "val=\${$v:-}"
  if [ -n "$val" ]; then
    set_count=$((set_count + 1))
  else
    missing="$missing $v"
  fi
done

if [ "$set_count" -eq 0 ]; then
  signing_enabled=0
  echo "package-macos-dmg: no Apple signing secrets set; building unsigned .app and .dmg"
elif [ "$set_count" -eq 5 ]; then
  signing_enabled=1
else
  echo "ERROR: Apple signing secrets are all-or-none; missing:$missing" >&2
  exit 1
fi

if [ "$(uname -s)" != "Darwin" ]; then
  echo "ERROR: package-macos-dmg.sh must be run on macOS (detected $(uname -s))" >&2
  exit 1
fi

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/.." && pwd)

# Verify static packaging inputs in the repository.
plist_tmpl="$repo_root/packaging/macos/Info.plist.tmpl"
assets_dir="$repo_root/packaging/assets"
if [ ! -f "$plist_tmpl" ]; then
  echo "ERROR: missing Info.plist template: $plist_tmpl" >&2
  exit 1
fi
for asset in AppIcon.icns MenuBarIconTemplate.png MenuBarIconTemplate@2x.png MenuBarIconTemplate@3x.png; do
  if [ ! -f "$assets_dir/$asset" ]; then
    echo "ERROR: missing packaging asset: $assets_dir/$asset" >&2
    exit 1
  fi
done

# Select DMG creation tool before doing any expensive build work.
CREATE_DMG=${CREATE_DMG:-create-dmg}
dmg_tool_override=${OBELO_DMG_TOOL:-}
if [ -n "$dmg_tool_override" ]; then
  case "$dmg_tool_override" in
    create-dmg)
      if ! command -v "$CREATE_DMG" >/dev/null 2>&1; then
        echo "ERROR: OBELO_DMG_TOOL=create-dmg requested but '$CREATE_DMG' was not found" >&2
        exit 1
      fi
      dmg_tool=create-dmg
      ;;
    hdiutil)
      dmg_tool=hdiutil
      ;;
    *)
      echo "ERROR: unsupported OBELO_DMG_TOOL '$dmg_tool_override' (expected create-dmg or hdiutil)" >&2
      exit 2
      ;;
  esac
else
  if command -v "$CREATE_DMG" >/dev/null 2>&1; then
    dmg_tool=create-dmg
  elif [ "${OBELO_ALLOW_HDIUTIL_FALLBACK:-}" = "1" ]; then
    dmg_tool=hdiutil
    echo "package-macos-dmg: create-dmg not found; using hdiutil fallback (OBELO_ALLOW_HDIUTIL_FALLBACK=1)"
  else
    echo "ERROR: create-dmg not found ($CREATE_DMG). Install with 'brew install create-dmg' or set OBELO_ALLOW_HDIUTIL_FALLBACK=1 for an unstyled local DMG." >&2
    exit 1
  fi
fi

tmp=$(mktemp -d)
keychain=""
orig_keychains_file="$tmp/orig-keychains.txt"
keychains_modified=0

set_user_keychains_from_file() {
  kc_list_file=$1
  extra_kc=${2:-}
  set --
  if [ -f "$kc_list_file" ]; then
    while IFS= read -r kc_entry; do
      [ -n "$kc_entry" ] || continue
      set -- "$@" "$kc_entry"
    done < "$kc_list_file"
  fi
  if [ -n "$extra_kc" ]; then
    set -- "$@" "$extra_kc"
  fi
  if [ $# -gt 0 ]; then
    security list-keychains -d user -s "$@"
  fi
}

cleanup() {
  rc=$?
  trap - EXIT INT TERM
  if [ -n "$keychain" ] && [ -f "$keychain" ]; then
    security delete-keychain "$keychain" >/dev/null 2>&1 || true
  fi
  if [ "$keychains_modified" = "1" ] && [ -s "$orig_keychains_file" ]; then
    set_user_keychains_from_file "$orig_keychains_file" >/dev/null 2>&1 || true
  fi
  if [ -n "$tmp" ] && [ -d "$tmp" ]; then
    rm -rf "$tmp"
  fi
  exit "$rc"
}
trap cleanup EXIT INT TERM

decode_base64() {
  if printf 'YQ==' | base64 --decode >/dev/null 2>&1; then
    tr -d '\r\n ' | base64 --decode
  else
    tr -d '\r\n ' | base64 -D
  fi
}

# Resolve <darwin-archive-or-dir> into a payload directory holding all 8 required files.
payload_dir=""
if [ -d "$input_path" ]; then
  payload_dir=$(CDPATH= cd -- "$input_path" && pwd)
else
  case "$input_path" in
    *.tar.gz|*.tgz)
      extract_dir="$tmp/extract"
      mkdir -p "$extract_dir"
      tar -xzf "$input_path" -C "$extract_dir"
      if [ -f "$extract_dir/obelo" ]; then
        payload_dir="$extract_dir"
      else
        match_count=0
        for candidate in "$extract_dir"/*; do
          if [ -d "$candidate" ] && [ -f "$candidate/obelo" ]; then
            payload_dir="$candidate"
            match_count=$((match_count + 1))
          fi
        done
        if [ "$match_count" -ne 1 ]; then
          echo "ERROR: archive '$input_path' does not contain a single directory with obelo" >&2
          exit 1
        fi
      fi
      ;;
    *)
      if [ ! -x "$input_path" ]; then
        echo "ERROR: '$input_path' must be a .tar.gz release archive, a payload directory, or an executable obelo binary" >&2
        exit 2
      fi
      if [ -z "${PACKAGE_FFMPEG_DARWIN_DIR:-}" ] || [ ! -d "$PACKAGE_FFMPEG_DARWIN_DIR" ]; then
        echo "ERROR: passing a bare obelo binary requires PACKAGE_FFMPEG_DARWIN_DIR set to the ffmpeg macOS inputs directory" >&2
        exit 2
      fi
      ffmpeg_dir=$(CDPATH= cd -- "$PACKAGE_FFMPEG_DARWIN_DIR" && pwd)
      ffmpeg_zip="martin-riedl-9.0.2-macos-${arch}-ffmpeg.zip"
      ffprobe_zip="martin-riedl-9.0.2-macos-${arch}-ffprobe.zip"
      ffmpeg_versions="martin-riedl-9.0.2-macos-${arch}-versions.txt"
      for f in "$ffmpeg_zip" "$ffprobe_zip" "$ffmpeg_versions" ffmpeg-9.0.2.tar.xz; do
        if [ ! -f "$ffmpeg_dir/$f" ]; then
          echo "ERROR: PACKAGE_FFMPEG_DARWIN_DIR ($ffmpeg_dir) is missing $f" >&2
          exit 2
        fi
      done
      if [ "$arch" = "arm64" ]; then
        ffmpeg_build_id="1789931890_9.0.2"
        ffmpeg_mirror_tag="ci-ffmpeg-9.0.2-macos-arm64"
      else
        ffmpeg_build_id="1789931006_9.0.2"
        ffmpeg_mirror_tag="ci-ffmpeg-9.0.2-macos-amd64"
      fi
      payload_dir="$tmp/payload"
      mkdir -p "$payload_dir"
      cp -f "$input_path" "$payload_dir/obelo"
      chmod 755 "$payload_dir/obelo"
      cp -f "$repo_root/LICENSE" "$repo_root/README.md" "$payload_dir/"
      unzip -j -q "$ffmpeg_dir/$ffmpeg_zip" ffmpeg -d "$payload_dir"
      unzip -j -q "$ffmpeg_dir/$ffprobe_zip" ffprobe -d "$payload_dir"
      chmod 755 "$payload_dir/ffmpeg" "$payload_dir/ffprobe"
      tar -xJOf "$ffmpeg_dir/ffmpeg-9.0.2.tar.xz" ffmpeg-9.0.2/COPYING.GPLv3 > "$payload_dir/FFMPEG-LICENSE.txt"
      cp -f "$ffmpeg_dir/$ffmpeg_versions" "$payload_dir/FFMPEG-VERSIONS.txt"
      cat > "$payload_dir/FFMPEG-SOURCE.txt" <<SRC
ffmpeg and ffprobe in this archive are unmodified FFmpeg 9.0.2 builds (macOS ${arch},
static, GPL v3: --enable-gpl --enable-version3) made by Martin Riedl's build server.
FFmpeg is licensed under the GPL; the license text is in FFMPEG-LICENSE.txt. Obelo
runs them as separate programs. The libraries linked in, with their versions, are
listed in FFMPEG-VERSIONS.txt. If this archive was signed, ffmpeg and ffprobe carry
Obelo's signature instead of the builder's; the code is otherwise unchanged.

Corresponding source:
  Build               https://ffmpeg.martin-riedl.de/info/detail/macos/${arch}/${ffmpeg_build_id}
  FFmpeg 9.0.2        https://ffmpeg.org/releases/ffmpeg-9.0.2.tar.xz
  Build script        https://git.martin-riedl.de/ffmpeg/build-script
                      commit 6a611e19870e197bc37c6e4c7fccddebd3715466 (Apache-2.0),
                      which pins every library listed in FFMPEG-VERSIONS.txt

The original build zips, the FFmpeg source tarball and a snapshot of the build script
are also attached to the project release "${ffmpeg_mirror_tag}":
  https://github.com/goozakdev/obelo-server/releases/tag/${ffmpeg_mirror_tag}
SRC
      ;;
  esac
fi

# Validate all required payload files are present before building the Swift wrapper.
missing_files=
for f in obelo ffmpeg ffprobe LICENSE README.md FFMPEG-LICENSE.txt FFMPEG-VERSIONS.txt FFMPEG-SOURCE.txt; do
  if [ ! -f "$payload_dir/$f" ] || [ ! -s "$payload_dir/$f" ]; then
    missing_files="$missing_files $f"
  fi
done
if [ -n "$missing_files" ]; then
  echo "ERROR: darwin payload ($payload_dir) is missing required files:$missing_files" >&2
  exit 1
fi
for bin in obelo ffmpeg ffprobe; do
  if [ ! -x "$payload_dir/$bin" ]; then
    echo "ERROR: darwin payload binary is not executable: $payload_dir/$bin" >&2
    exit 1
  fi
done

# Step 1: Build (or reuse) the native Swift menu bar wrapper executable.
if [ -n "${OBELO_MACOS_WRAPPER_BIN:-}" ]; then
  wrapper_bin=$OBELO_MACOS_WRAPPER_BIN
  if [ ! -f "$wrapper_bin" ] || [ ! -x "$wrapper_bin" ]; then
    echo "ERROR: OBELO_MACOS_WRAPPER_BIN is not an executable file: $wrapper_bin" >&2
    exit 1
  fi
else
  if ! command -v swift >/dev/null 2>&1; then
    echo "ERROR: swift toolchain not found on PATH" >&2
    exit 1
  fi
  swift_pkg_dir="$repo_root/packaging/macos/ObeloServerApp"
  (
    cd "$swift_pkg_dir"
    swift build -c release --arch "$swift_arch"
  )
  swift_bin_dir=$(
    cd "$swift_pkg_dir"
    swift build -c release --arch "$swift_arch" --show-bin-path
  )
  wrapper_bin="$swift_bin_dir/ObeloServerApp"
  if [ ! -f "$wrapper_bin" ] || [ ! -x "$wrapper_bin" ]; then
    echo "ERROR: built Swift wrapper not found at $wrapper_bin" >&2
    exit 1
  fi
fi

# Step 2: Assemble Obelo Server.app.
app_stage="$tmp/app-stage"
app_path="$app_stage/Obelo Server.app"
mkdir -p "$app_path/Contents/MacOS" "$app_path/Contents/Resources"

sed \
  -e "s|__VERSION__|${version}|g" \
  -e "s|__BUILD_VERSION__|${build_version}|g" \
  "$plist_tmpl" > "$app_path/Contents/Info.plist"

if grep -Eq '__VERSION__|__BUILD_VERSION__' "$app_path/Contents/Info.plist"; then
  echo "ERROR: unreplaced placeholder remaining in rendered Info.plist" >&2
  exit 1
fi
plutil -lint "$app_path/Contents/Info.plist" >/dev/null

printf 'APPL????' > "$app_path/Contents/PkgInfo"

cp -f "$wrapper_bin" "$app_path/Contents/MacOS/Obelo Server"
cp -f "$payload_dir/obelo" "$app_path/Contents/MacOS/obelo"
cp -f "$payload_dir/ffmpeg" "$app_path/Contents/MacOS/ffmpeg"
cp -f "$payload_dir/ffprobe" "$app_path/Contents/MacOS/ffprobe"
chmod 755 \
  "$app_path/Contents/MacOS/Obelo Server" \
  "$app_path/Contents/MacOS/obelo" \
  "$app_path/Contents/MacOS/ffmpeg" \
  "$app_path/Contents/MacOS/ffprobe"

cp -f \
  "$assets_dir/AppIcon.icns" \
  "$assets_dir/MenuBarIconTemplate.png" \
  "$assets_dir/MenuBarIconTemplate@2x.png" \
  "$assets_dir/MenuBarIconTemplate@3x.png" \
  "$payload_dir/LICENSE" \
  "$payload_dir/README.md" \
  "$payload_dir/FFMPEG-LICENSE.txt" \
  "$payload_dir/FFMPEG-VERSIONS.txt" \
  "$payload_dir/FFMPEG-SOURCE.txt" \
  "$app_path/Contents/Resources/"
chmod 644 "$app_path/Contents/Resources/"*

# Remove extended attributes (e.g. FinderInfo, provenance) that make codesign fail.
xattr -cr "$app_path"

# Step 3: Code sign Obelo Server.app (inside-out) when all 5 Apple secrets are present.
identity=""
timestamp_flag="--timestamp"
if [ "$signing_enabled" -eq 1 ]; then
  (
    umask 077
    printf '%s' "$OBELO_APPLE_P12_BASE64" | decode_base64 > "$tmp/cert.p12"
    printf '%s' "$OBELO_APPLE_API_KEY_P8_BASE64" | decode_base64 > "$tmp/AuthKey.p8"
  )

  kc_pass=$(openssl rand -hex 24)
  keychain="$tmp/obelo-signing.keychain-db"

  security list-keychains -d user \
    | sed -e 's/^[[:space:]]*"//' -e 's/"[[:space:]]*$//' -e '/^$/d' \
    > "$orig_keychains_file"

  security create-keychain -p "$kc_pass" "$keychain"
  security set-keychain-settings -lut 21600 "$keychain"
  security unlock-keychain -p "$kc_pass" "$keychain"

  set_user_keychains_from_file "$orig_keychains_file" "$keychain"
  keychains_modified=1

  security import "$tmp/cert.p12" \
    -f pkcs12 \
    -k "$keychain" \
    -P "$OBELO_APPLE_P12_PASSWORD" \
    -T /usr/bin/codesign \
    -T /usr/bin/security \
    >/dev/null

  security set-key-partition-list \
    -S apple-tool:,apple:,codesign: \
    -s -k "$kc_pass" \
    "$keychain" \
    >/dev/null

  identity=$(security find-identity -v -p codesigning "$keychain" \
    | awk '/"Developer ID Application:/ { print $2; exit }')

  if [ -n "${OBELO_APPLE_SKIP_NOTARIZE:-}" ]; then
    timestamp_flag="--timestamp=none"
    if [ -z "$identity" ]; then
      identity=$(security find-identity -p codesigning "$keychain" \
        | awk '/^[[:space:]]*[0-9]+\)[[:space:]]+[0-9A-Fa-f]{40}[[:space:]]/ { print $2; exit }')
    fi
  fi

  if [ -z "$identity" ]; then
    echo "ERROR: no usable code signing identity found in imported .p12 (expected Developer ID Application certificate)" >&2
    exit 1
  fi

  for bin in \
    "$app_path/Contents/MacOS/obelo" \
    "$app_path/Contents/MacOS/ffmpeg" \
    "$app_path/Contents/MacOS/ffprobe" \
    "$app_path/Contents/MacOS/Obelo Server"
  do
    codesign --force --options runtime "$timestamp_flag" --keychain "$keychain" --sign "$identity" "$bin"
  done
  codesign --force --options runtime "$timestamp_flag" --keychain "$keychain" --sign "$identity" "$app_path"

  codesign --verify --deep --strict --verbose=2 "$app_path"
fi

# Step 4: Create obelo_<version>_darwin_<arch>.dmg.
dmg_name="obelo_${version}_darwin_${arch}.dmg"
tmp_dmg="$tmp/$dmg_name"
dmg_src="$tmp/dmg-src"
mkdir -p "$dmg_src"
cp -Rp "$app_path" "$dmg_src/Obelo Server.app"

if [ "$dmg_tool" = "create-dmg" ]; then
  set -- \
    --volname "Obelo Server" \
    --volicon "$assets_dir/AppIcon.icns" \
    --window-pos 200 120 \
    --window-size 600 400 \
    --icon-size 100 \
    --icon "Obelo Server.app" 160 190 \
    --hide-extension "Obelo Server.app" \
    --app-drop-link 440 190 \
    --no-internet-enable
  if [ "${OBELO_CREATE_DMG_SKIP_JENKINS:-}" = "1" ]; then
    set -- "$@" --skip-jenkins
  fi
  "$CREATE_DMG" "$@" "$tmp_dmg" "$dmg_src"
else
  ln -s /Applications "$dmg_src/Applications"
  hdiutil create \
    -volname "Obelo Server" \
    -srcfolder "$dmg_src" \
    -ov \
    -format UDZO \
    -imagekey zlib-level=9 \
    "$tmp_dmg"
fi

# Step 5: Sign, notarize, staple, and validate the .dmg (when all 5 Apple secrets are set).
if [ "$signing_enabled" -eq 1 ]; then
  codesign --force "$timestamp_flag" --keychain "$keychain" --sign "$identity" "$tmp_dmg"
  codesign --verify --verbose=2 "$tmp_dmg"

  if [ -n "${OBELO_APPLE_SKIP_NOTARIZE:-}" ]; then
    echo "package-macos-dmg: signed .app and .dmg; notarization skipped (OBELO_APPLE_SKIP_NOTARIZE)"
  else
    notary_out="$tmp/notary-submit.json"
    notary_rc=0
    xcrun notarytool submit "$tmp_dmg" \
      --key "$tmp/AuthKey.p8" \
      --key-id "$OBELO_APPLE_API_KEY_ID" \
      --issuer "$OBELO_APPLE_API_ISSUER_ID" \
      --wait \
      --output-format json > "$notary_out" 2>&1 || notary_rc=$?

    notary_status=$(sed -n 's/.*"status"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$notary_out" | head -n 1)
    notary_id=$(sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$notary_out" | head -n 1)

    if [ "$notary_rc" -ne 0 ] || [ "$notary_status" != "Accepted" ]; then
      echo "ERROR: Apple notarization failed (exit=$notary_rc status=${notary_status:-unknown})" >&2
      cat "$notary_out" >&2
      if [ -n "$notary_id" ]; then
        echo "=== notarytool log ($notary_id) ===" >&2
        xcrun notarytool log "$notary_id" \
          --key "$tmp/AuthKey.p8" \
          --key-id "$OBELO_APPLE_API_KEY_ID" \
          --issuer "$OBELO_APPLE_API_ISSUER_ID" >&2 || true
      fi
      exit 1
    fi

    xcrun stapler staple "$tmp_dmg"
    xcrun stapler validate "$tmp_dmg"
    spctl -a -t open --context context:primary-signature -v "$tmp_dmg"
    echo "package-macos-dmg: signed, notarized, stapled, and verified $dmg_name"
  fi
fi

mkdir -p "$out_dir"
out_dir=$(CDPATH= cd -- "$out_dir" && pwd)
dmg_path="$out_dir/$dmg_name"
mv -f "$tmp_dmg" "$dmg_path"
echo "wrote $dmg_path"
