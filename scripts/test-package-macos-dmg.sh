#!/bin/sh
# Self-test for scripts/package-macos-dmg.sh.
#
# Verifies:
#   1. POSIX shell syntax (sh -n).
#   2. Argument, version, missing-file, and create-dmg-requirement validation.
#   3. All-or-none Apple secret contract (1-4 secrets fail naming missing vars).
#   4. create-dmg CLI flags via a shim executable.
#   5. End-to-end unsigned .app + .dmg build using the real Swift Obelo Server binary
#      and a mock darwin release tarball, mounting and inspecting the resulting .dmg.
#   6. Bare obelo binary + PACKAGE_FFMPEG_DARWIN_DIR input mode (arm64 and amd64).
#   7. End-to-end inside-out codesign + ephemeral keychain + .dmg signing +
#      keychain cleanup verification using a temporary self-signed code-signing cert
#      and OBELO_APPLE_SKIP_NOTARIZE=1.
#   8. darwin/amd64 support: filename auto-detection with real Swift x86_64 build,
#      explicit 4th [arch] argument, and OBELO_DARWIN_ARCH override.
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/.." && pwd)
pkg_script="$script_dir/package-macos-dmg.sh"

tmpdir=$(mktemp -d)
mounted_dir=""

cleanup() {
  rc=$?
  trap - EXIT INT TERM
  if [ -n "$mounted_dir" ] && [ -d "$mounted_dir" ]; then
    hdiutil detach "$mounted_dir" -force >/dev/null 2>&1 || true
  fi
  rm -rf -- "$tmpdir"
  exit "$rc"
}
trap cleanup EXIT INT TERM

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

expect_fail() {
  desc=$1
  shift
  out_file="$tmpdir/last-err.txt"
  if "$@" >"$out_file" 2>&1; then
    cat "$out_file" >&2
    fail "$desc (expected non-zero exit, got 0)"
  fi
}

expect_exit() {
  want_rc=$1
  desc=$2
  shift 2
  out_file="$tmpdir/last-err.txt"
  got_rc=0
  "$@" >"$out_file" 2>&1 || got_rc=$?
  if [ "$got_rc" -ne "$want_rc" ]; then
    cat "$out_file" >&2
    fail "$desc (expected exit $want_rc, got $got_rc)"
  fi
}

assert_contains() {
  file=$1
  needle=$2
  desc=$3
  if ! grep -Fq -- "$needle" "$file"; then
    echo "--- output ---" >&2
    cat "$file" >&2
    echo "--------------" >&2
    fail "$desc (missing '$needle')"
  fi
}

# Clear any ambient Apple signing secrets so tests are hermetic.
unset OBELO_APPLE_P12_BASE64 OBELO_APPLE_P12_PASSWORD \
      OBELO_APPLE_API_KEY_P8_BASE64 OBELO_APPLE_API_KEY_ID \
      OBELO_APPLE_API_ISSUER_ID OBELO_APPLE_SKIP_NOTARIZE \
      OBELO_DARWIN_ARCH OBELO_MACOS_WRAPPER_BIN OBELO_BUILD_VERSION \
      CREATE_DMG OBELO_DMG_TOOL OBELO_ALLOW_HDIUTIL_FALLBACK \
      OBELO_CREATE_DMG_SKIP_JENKINS PACKAGE_FFMPEG_DARWIN_DIR

echo "==> 1. POSIX shell syntax check"
sh -n "$pkg_script"

echo "==> 2. Argument, version, arch, and input validation"
expect_exit 2 "no args" "$pkg_script"
expect_exit 2 "too few args" "$pkg_script" 0.2.0 "$tmpdir"
expect_exit 2 "too many args" "$pkg_script" 0.2.0 "$tmpdir" "$tmpdir/out" arm64 extra
expect_exit 2 "invalid arch positional arg" "$pkg_script" 0.2.0 "$tmpdir" "$tmpdir/out" x86_64
assert_contains "$tmpdir/last-err.txt" "unsupported arch" "invalid arch error message"
expect_exit 2 "empty arch positional arg" "$pkg_script" 0.2.0 "$tmpdir" "$tmpdir/out" ""
expect_exit 2 "invalid OBELO_DARWIN_ARCH" \
  env OBELO_DARWIN_ARCH=386 "$pkg_script" 0.2.0 "$tmpdir" "$tmpdir/out"
assert_contains "$tmpdir/last-err.txt" "unsupported arch" "invalid OBELO_DARWIN_ARCH error message"
expect_fail "empty version" "$pkg_script" "" "$tmpdir" "$tmpdir/out"
expect_fail "leading v version" "$pkg_script" "v0.2.0" "$tmpdir" "$tmpdir/out"
expect_fail "non-semver version" "$pkg_script" "latest" "$tmpdir" "$tmpdir/out"
expect_fail "version with slash" "$pkg_script" "0.2.0/evil" "$tmpdir" "$tmpdir/out"
expect_fail "missing input path" "$pkg_script" 0.2.0 "$tmpdir/does-not-exist" "$tmpdir/out"
expect_fail "missing create-dmg without fallback" \
  env CREATE_DMG="$tmpdir/nonexistent-create-dmg" "$pkg_script" 0.2.0 "$tmpdir" "$tmpdir/out"
assert_contains "$tmpdir/last-err.txt" "create-dmg not found" "missing create-dmg error message"

# Incomplete directory missing required files.
mkdir -p "$tmpdir/incomplete-dir"
printf '#!/bin/sh\nexit 0\n' > "$tmpdir/incomplete-dir/obelo"
chmod 755 "$tmpdir/incomplete-dir/obelo"
expect_fail "incomplete payload dir" \
  env OBELO_ALLOW_HDIUTIL_FALLBACK=1 "$pkg_script" 0.2.0 "$tmpdir/incomplete-dir" "$tmpdir/out"
assert_contains "$tmpdir/last-err.txt" "ffmpeg" "missing ffmpeg listed"
assert_contains "$tmpdir/last-err.txt" "FFMPEG-LICENSE.txt" "missing FFMPEG-LICENSE.txt listed"

echo "==> 3. Partial Apple secrets (all-or-none contract)"
expect_fail "1 of 5 secrets" \
  env OBELO_APPLE_P12_BASE64="abc" OBELO_ALLOW_HDIUTIL_FALLBACK=1 \
  "$pkg_script" 0.2.0 "$tmpdir/incomplete-dir" "$tmpdir/out"
assert_contains "$tmpdir/last-err.txt" "OBELO_APPLE_P12_PASSWORD" "1/5 missing P12_PASSWORD"
assert_contains "$tmpdir/last-err.txt" "OBELO_APPLE_API_KEY_P8_BASE64" "1/5 missing API_KEY_P8_BASE64"
assert_contains "$tmpdir/last-err.txt" "OBELO_APPLE_API_KEY_ID" "1/5 missing API_KEY_ID"
assert_contains "$tmpdir/last-err.txt" "OBELO_APPLE_API_ISSUER_ID" "1/5 missing API_ISSUER_ID"

expect_fail "4 of 5 secrets" \
  env \
    OBELO_APPLE_P12_BASE64="abc" \
    OBELO_APPLE_P12_PASSWORD="pw" \
    OBELO_APPLE_API_KEY_P8_BASE64="def" \
    OBELO_APPLE_API_KEY_ID="KEYID123" \
    OBELO_ALLOW_HDIUTIL_FALLBACK=1 \
  "$pkg_script" 0.2.0 "$tmpdir/incomplete-dir" "$tmpdir/out"
assert_contains "$tmpdir/last-err.txt" "OBELO_APPLE_API_ISSUER_ID" "4/5 missing ISSUER_ID"

# Compile a tiny genuine arm64 Mach-O stub executable for realistic obelo/ffmpeg/ffprobe tests.
cat > "$tmpdir/stub.c" <<'EOF'
int main(void) { return 0; }
EOF
cc -arch arm64 -O2 "$tmpdir/stub.c" -o "$tmpdir/macho-stub"
chmod 755 "$tmpdir/macho-stub"

# Build a realistic mock darwin release tarball matching scripts/package-release.sh output.
mock_name="obelo_0.2.0-rc.1_darwin_arm64"
mock_stage="$tmpdir/mock-stage/$mock_name"
mkdir -p "$mock_stage"
cp -f "$tmpdir/macho-stub" "$mock_stage/obelo"
cp -f "$tmpdir/macho-stub" "$mock_stage/ffmpeg"
cp -f "$tmpdir/macho-stub" "$mock_stage/ffprobe"
chmod 755 "$mock_stage/obelo" "$mock_stage/ffmpeg" "$mock_stage/ffprobe"
cp -f "$repo_root/LICENSE" "$repo_root/README.md" "$mock_stage/"
printf 'GNU GENERAL PUBLIC LICENSE Version 3\n' > "$mock_stage/FFMPEG-LICENSE.txt"
printf 'ffmpeg 9.0.2\n' > "$mock_stage/FFMPEG-VERSIONS.txt"
printf 'Martin Riedl FFmpeg 9.0.2 source info\n' > "$mock_stage/FFMPEG-SOURCE.txt"

mock_tar="$tmpdir/$mock_name.tar.gz"
tar -C "$tmpdir/mock-stage" -czf "$mock_tar" "$mock_name"

echo "==> 4. create-dmg CLI flags check (via shim)"
shim_args_file="$tmpdir/create-dmg-args.txt"
cat > "$tmpdir/fake-create-dmg" <<EOF
#!/bin/sh
set -eu
prev=""
last=""
for arg in "\$@"; do
  printf '%s\n' "\$arg" >> "$shim_args_file"
  prev=\$last
  last=\$arg
done
dmg_out=\$prev
src_dir=\$last
[ -d "\$src_dir/Obelo Server.app" ] || { echo "missing Obelo Server.app in \$src_dir" >&2; exit 1; }
printf 'FAKE_DMG' > "\$dmg_out"
EOF
chmod 755 "$tmpdir/fake-create-dmg"

CREATE_DMG="$tmpdir/fake-create-dmg" \
OBELO_MACOS_WRAPPER_BIN="$tmpdir/macho-stub" \
  "$pkg_script" 0.2.0-rc.1 "$mock_tar" "$tmpdir/out-shim"

[ -f "$tmpdir/out-shim/obelo_0.2.0-rc.1_darwin_arm64.dmg" ] || fail "shim dmg not created"
assert_contains "$shim_args_file" "--volname" "create-dmg --volname"
assert_contains "$shim_args_file" "Obelo Server" "create-dmg volume name"
assert_contains "$shim_args_file" "--volicon" "create-dmg --volicon"
assert_contains "$shim_args_file" "$repo_root/packaging/assets/AppIcon.icns" "create-dmg volicon path"
assert_contains "$shim_args_file" "--window-pos" "create-dmg --window-pos"
assert_contains "$shim_args_file" "--window-size" "create-dmg --window-size"
assert_contains "$shim_args_file" "--icon-size" "create-dmg --icon-size"
assert_contains "$shim_args_file" "--hide-extension" "create-dmg --hide-extension"
assert_contains "$shim_args_file" "--app-drop-link" "create-dmg --app-drop-link"
assert_contains "$shim_args_file" "--no-internet-enable" "create-dmg --no-internet-enable"

echo "==> 5. End-to-end unsigned .app + .dmg build with REAL Swift Obelo Server binary"
# Run from a different working directory ($tmpdir) to verify repo-root resolution.
(
  cd "$tmpdir"
  OBELO_ALLOW_HDIUTIL_FALLBACK=1 \
    "$pkg_script" 0.2.0-rc.1 "$mock_tar" "$tmpdir/out-unsigned"
)

unsigned_dmg="$tmpdir/out-unsigned/obelo_0.2.0-rc.1_darwin_arm64.dmg"
[ -f "$unsigned_dmg" ] || fail "unsigned dmg missing: $unsigned_dmg"

mounted_dir="$tmpdir/mnt-unsigned"
mkdir -p "$mounted_dir"
hdiutil attach -nobrowse -readonly -mountpoint "$mounted_dir" "$unsigned_dmg" >/dev/null

app="$mounted_dir/Obelo Server.app"
[ -d "$app" ] || fail "Obelo Server.app missing inside dmg"
[ -L "$mounted_dir/Applications" ] || fail "Applications symlink missing inside dmg"
app_link_target=$(readlink "$mounted_dir/Applications")
[ "$app_link_target" = "/Applications" ] || fail "Applications symlink target '$app_link_target' != '/Applications'"

plutil -lint "$app/Contents/Info.plist" >/dev/null
short_ver=$(plutil -extract CFBundleShortVersionString raw "$app/Contents/Info.plist")
build_ver=$(plutil -extract CFBundleVersion raw "$app/Contents/Info.plist")
bundle_exec=$(plutil -extract CFBundleExecutable raw "$app/Contents/Info.plist")
bundle_id=$(plutil -extract CFBundleIdentifier raw "$app/Contents/Info.plist")
[ "$short_ver" = "0.2.0-rc.1" ] || fail "CFBundleShortVersionString='$short_ver', expected '0.2.0-rc.1'"
[ "$build_ver" = "0.2.0" ] || fail "CFBundleVersion='$build_ver', expected '0.2.0'"
[ "$bundle_exec" = "Obelo Server" ] || fail "CFBundleExecutable='$bundle_exec', expected 'Obelo Server'"
[ "$bundle_id" = "dev.goozak.obelo-server" ] || fail "CFBundleIdentifier='$bundle_id', expected 'dev.goozak.obelo-server'"

pkginfo=$(cat "$app/Contents/PkgInfo")
[ "$pkginfo" = "APPL????" ] || fail "PkgInfo='$pkginfo', expected 'APPL????'"

for bin in "Obelo Server" obelo ffmpeg ffprobe; do
  [ -f "$app/Contents/MacOS/$bin" ] && [ -x "$app/Contents/MacOS/$bin" ] \
    || fail "missing or non-executable Contents/MacOS/$bin"
done

wrapper_file_desc=$(file "$app/Contents/MacOS/Obelo Server")
case "$wrapper_file_desc" in
  *"Mach-O 64-bit executable arm64"*) ;;
  *) fail "Obelo Server binary is not arm64 Mach-O: $wrapper_file_desc" ;;
esac

for res in \
  AppIcon.icns \
  MenuBarIconTemplate.png \
  MenuBarIconTemplate@2x.png \
  MenuBarIconTemplate@3x.png \
  LICENSE \
  README.md \
  FFMPEG-LICENSE.txt \
  FFMPEG-VERSIONS.txt \
  FFMPEG-SOURCE.txt
do
  [ -f "$app/Contents/Resources/$res" ] && [ -s "$app/Contents/Resources/$res" ] \
    || fail "missing or empty Contents/Resources/$res"
done

# Save a copy of the built real Swift wrapper for the remaining tests to avoid re-running swift build.
real_wrapper="$tmpdir/ObeloServerApp-real"
cp -f "$app/Contents/MacOS/Obelo Server" "$real_wrapper"
chmod 755 "$real_wrapper"

hdiutil detach "$mounted_dir" >/dev/null
mounted_dir=""

echo "==> 6. Bare obelo binary + PACKAGE_FFMPEG_DARWIN_DIR input mode (arm64 and amd64)"
ffmpeg_inputs="$tmpdir/ffmpeg-inputs"
mkdir -p "$ffmpeg_inputs/work/ffmpeg-9.0.2"
cp -f "$tmpdir/macho-stub" "$ffmpeg_inputs/work/ffmpeg"
cp -f "$tmpdir/macho-stub" "$ffmpeg_inputs/work/ffprobe"
(cd "$ffmpeg_inputs/work" && zip -q "$ffmpeg_inputs/martin-riedl-9.0.2-macos-arm64-ffmpeg.zip" ffmpeg)
(cd "$ffmpeg_inputs/work" && zip -q "$ffmpeg_inputs/martin-riedl-9.0.2-macos-arm64-ffprobe.zip" ffprobe)
printf 'ffmpeg 9.0.2 arm64 mock\n' > "$ffmpeg_inputs/martin-riedl-9.0.2-macos-arm64-versions.txt"
printf 'GPLv3 mock license\n' > "$ffmpeg_inputs/work/ffmpeg-9.0.2/COPYING.GPLv3"
tar -C "$ffmpeg_inputs/work" -cJf "$ffmpeg_inputs/ffmpeg-9.0.2.tar.xz" ffmpeg-9.0.2/COPYING.GPLv3

# Also stage a shim that captures FFMPEG-SOURCE.txt from the staged app bundle.
bare_src_capture="$tmpdir/bare-ffmpeg-source.txt"
cat > "$tmpdir/fake-create-dmg-capture-src" <<EOF
#!/bin/sh
set -eu
prev=""
last=""
for arg in "\$@"; do
  prev=\$last
  last=\$arg
done
cp -f "\$last/Obelo Server.app/Contents/Resources/FFMPEG-SOURCE.txt" "$bare_src_capture"
printf 'FAKE_DMG' > "\$prev"
EOF
chmod 755 "$tmpdir/fake-create-dmg-capture-src"

PACKAGE_FFMPEG_DARWIN_DIR="$ffmpeg_inputs" \
OBELO_MACOS_WRAPPER_BIN="$real_wrapper" \
CREATE_DMG="$tmpdir/fake-create-dmg-capture-src" \
  "$pkg_script" 0.0.0-dev "$tmpdir/macho-stub" "$tmpdir/out-bare"

[ -f "$tmpdir/out-bare/obelo_0.0.0-dev_darwin_arm64.dmg" ] || fail "bare-binary arm64 dmg not created"
assert_contains "$bare_src_capture" "1789931890_9.0.2" "arm64 FFMPEG-SOURCE build id"
assert_contains "$bare_src_capture" "ci-ffmpeg-9.0.2-macos-arm64" "arm64 FFMPEG-SOURCE mirror tag"

# Compile a genuine x86_64 Mach-O stub and stage amd64 FFmpeg inputs.
cc -arch x86_64 -O2 "$tmpdir/stub.c" -o "$tmpdir/macho-stub-x86_64"
chmod 755 "$tmpdir/macho-stub-x86_64"
mkdir -p "$ffmpeg_inputs/work-amd64"
cp -f "$tmpdir/macho-stub-x86_64" "$ffmpeg_inputs/work-amd64/ffmpeg"
cp -f "$tmpdir/macho-stub-x86_64" "$ffmpeg_inputs/work-amd64/ffprobe"
(cd "$ffmpeg_inputs/work-amd64" && zip -q "$ffmpeg_inputs/martin-riedl-9.0.2-macos-amd64-ffmpeg.zip" ffmpeg)
(cd "$ffmpeg_inputs/work-amd64" && zip -q "$ffmpeg_inputs/martin-riedl-9.0.2-macos-amd64-ffprobe.zip" ffprobe)
printf 'ffmpeg 9.0.2 amd64 mock\n' > "$ffmpeg_inputs/martin-riedl-9.0.2-macos-amd64-versions.txt"

PACKAGE_FFMPEG_DARWIN_DIR="$ffmpeg_inputs" \
OBELO_MACOS_WRAPPER_BIN="$tmpdir/macho-stub-x86_64" \
CREATE_DMG="$tmpdir/fake-create-dmg-capture-src" \
  "$pkg_script" 0.0.0-dev "$tmpdir/macho-stub-x86_64" "$tmpdir/out-bare-amd64" amd64

[ -f "$tmpdir/out-bare-amd64/obelo_0.0.0-dev_darwin_amd64.dmg" ] || fail "bare-binary amd64 dmg not created"
assert_contains "$bare_src_capture" "1789931006_9.0.2" "amd64 FFMPEG-SOURCE build id"
assert_contains "$bare_src_capture" "ci-ffmpeg-9.0.2-macos-amd64" "amd64 FFMPEG-SOURCE mirror tag"
assert_contains "$bare_src_capture" "macos/amd64/1789931006_9.0.2" "amd64 FFMPEG-SOURCE build URL"

echo "==> 7. Self-signed codesign + ephemeral keychain + .dmg signing + cleanup verification"
keychains_before=$(security list-keychains -d user)

# Generate a temporary self-signed code-signing certificate and export to .p12.
cat > "$tmpdir/cert.cnf" <<'EOF'
[req]
distinguished_name = req_dn
x509_extensions = v3_codesign
prompt = no

[req_dn]
CN = Obelo Test Code Signing

[v3_codesign]
basicConstraints = CA:FALSE
keyUsage = digitalSignature
extendedKeyUsage = codeSigning
EOF

openssl req -x509 -newkey rsa:2048 -nodes \
  -keyout "$tmpdir/test-sign.key" \
  -out "$tmpdir/test-sign.crt" \
  -days 1 \
  -config "$tmpdir/cert.cnf" >/dev/null 2>&1

p12_pass="test-p12-pass-$(openssl rand -hex 8)"
openssl pkcs12 -export \
  -inkey "$tmpdir/test-sign.key" \
  -in "$tmpdir/test-sign.crt" \
  -out "$tmpdir/test-sign.p12" \
  -passout "pass:$p12_pass" >/dev/null 2>&1

p12_b64=$(base64 < "$tmpdir/test-sign.p12" | tr -d '\r\n')
p8_b64=$(printf 'DUMMY_P8_KEY_FOR_SKIP_NOTARIZE_TEST' | base64 | tr -d '\r\n')

OBELO_APPLE_P12_BASE64="$p12_b64" \
OBELO_APPLE_P12_PASSWORD="$p12_pass" \
OBELO_APPLE_API_KEY_P8_BASE64="$p8_b64" \
OBELO_APPLE_API_KEY_ID="TESTKEYID0" \
OBELO_APPLE_API_ISSUER_ID="00000000-0000-0000-0000-000000000000" \
OBELO_APPLE_SKIP_NOTARIZE=1 \
OBELO_MACOS_WRAPPER_BIN="$real_wrapper" \
OBELO_ALLOW_HDIUTIL_FALLBACK=1 \
  "$pkg_script" 0.2.0 "$mock_tar" "$tmpdir/out-signed"

keychains_after=$(security list-keychains -d user)
if [ "$keychains_before" != "$keychains_after" ]; then
  echo "Keychains BEFORE:" >&2
  printf '%s\n' "$keychains_before" >&2
  echo "Keychains AFTER:" >&2
  printf '%s\n' "$keychains_after" >&2
  fail "ephemeral keychain leaked into security list-keychains"
fi

signed_dmg="$tmpdir/out-signed/obelo_0.2.0_darwin_arm64.dmg"
[ -f "$signed_dmg" ] || fail "signed dmg missing: $signed_dmg"

codesign --verify --verbose=2 "$signed_dmg" 2>&1

mounted_dir="$tmpdir/mnt-signed"
mkdir -p "$mounted_dir"
hdiutil attach -nobrowse -readonly -mountpoint "$mounted_dir" "$signed_dmg" >/dev/null

signed_app="$mounted_dir/Obelo Server.app"
codesign --verify --deep --strict --verbose=2 "$signed_app" 2>&1

for target in \
  "$signed_app" \
  "$signed_app/Contents/MacOS/Obelo Server" \
  "$signed_app/Contents/MacOS/obelo" \
  "$signed_app/Contents/MacOS/ffmpeg" \
  "$signed_app/Contents/MacOS/ffprobe"
do
  sig_info=$(codesign -dvv "$target" 2>&1)
  case "$sig_info" in
    *"Authority=Obelo Test Code Signing"*) ;;
    *) fail "missing expected Authority on $target: $sig_info" ;;
  esac
  case "$sig_info" in
    *"(runtime)"*) ;;
    *) fail "hardened runtime flag missing on $target: $sig_info" ;;
  esac
done

hdiutil detach "$mounted_dir" >/dev/null
mounted_dir=""

echo "==> 8. darwin/amd64 auto-detection (real Swift x86_64 build), explicit arg, and env override"
mock_amd64_name="obelo_0.2.0-rc.1_darwin_amd64"
mock_amd64_stage="$tmpdir/mock-stage-amd64/$mock_amd64_name"
mkdir -p "$mock_amd64_stage"
cp -f "$tmpdir/macho-stub-x86_64" "$mock_amd64_stage/obelo"
cp -f "$tmpdir/macho-stub-x86_64" "$mock_amd64_stage/ffmpeg"
cp -f "$tmpdir/macho-stub-x86_64" "$mock_amd64_stage/ffprobe"
chmod 755 "$mock_amd64_stage/obelo" "$mock_amd64_stage/ffmpeg" "$mock_amd64_stage/ffprobe"
cp -f "$repo_root/LICENSE" "$repo_root/README.md" "$mock_amd64_stage/"
printf 'GNU GENERAL PUBLIC LICENSE Version 3\n' > "$mock_amd64_stage/FFMPEG-LICENSE.txt"
printf 'ffmpeg 9.0.2\n' > "$mock_amd64_stage/FFMPEG-VERSIONS.txt"
printf 'Martin Riedl FFmpeg 9.0.2 amd64 source info\n' > "$mock_amd64_stage/FFMPEG-SOURCE.txt"

mock_amd64_tar="$tmpdir/$mock_amd64_name.tar.gz"
tar -C "$tmpdir/mock-stage-amd64" -czf "$mock_amd64_tar" "$mock_amd64_name"

# 8a. Auto-detect amd64 from archive filename and build the real x86_64 Swift wrapper.
OBELO_ALLOW_HDIUTIL_FALLBACK=1 \
  "$pkg_script" 0.2.0-rc.1 "$mock_amd64_tar" "$tmpdir/out-amd64-auto"

amd64_dmg="$tmpdir/out-amd64-auto/obelo_0.2.0-rc.1_darwin_amd64.dmg"
[ -f "$amd64_dmg" ] || fail "auto-detected amd64 dmg missing: $amd64_dmg"

mounted_dir="$tmpdir/mnt-amd64"
mkdir -p "$mounted_dir"
hdiutil attach -nobrowse -readonly -mountpoint "$mounted_dir" "$amd64_dmg" >/dev/null

amd64_app="$mounted_dir/Obelo Server.app"
[ -d "$amd64_app" ] || fail "Obelo Server.app missing inside amd64 dmg"
amd64_wrapper_desc=$(file "$amd64_app/Contents/MacOS/Obelo Server")
case "$amd64_wrapper_desc" in
  *"Mach-O 64-bit executable x86_64"*) ;;
  *) fail "Obelo Server binary is not x86_64 Mach-O: $amd64_wrapper_desc" ;;
esac
real_wrapper_x86_64="$tmpdir/ObeloServerApp-real-x86_64"
cp -f "$amd64_app/Contents/MacOS/Obelo Server" "$real_wrapper_x86_64"
chmod 755 "$real_wrapper_x86_64"

hdiutil detach "$mounted_dir" >/dev/null
mounted_dir=""

# 8b. Explicit 4th [arch] argument on a generic directory name (not containing _darwin_amd64).
generic_payload="$tmpdir/generic-payload"
cp -Rp "$mock_amd64_stage" "$generic_payload"

CREATE_DMG="$tmpdir/fake-create-dmg" \
OBELO_MACOS_WRAPPER_BIN="$real_wrapper_x86_64" \
  "$pkg_script" 0.2.0 "$generic_payload" "$tmpdir/out-amd64-arg" amd64
[ -f "$tmpdir/out-amd64-arg/obelo_0.2.0_darwin_amd64.dmg" ] || fail "explicit 4th arg amd64 dmg not created"

# 8c. OBELO_DARWIN_ARCH=amd64 env override on a generic directory name.
OBELO_DARWIN_ARCH=amd64 \
CREATE_DMG="$tmpdir/fake-create-dmg" \
OBELO_MACOS_WRAPPER_BIN="$real_wrapper_x86_64" \
  "$pkg_script" 0.2.0 "$generic_payload" "$tmpdir/out-amd64-env"
[ -f "$tmpdir/out-amd64-env/obelo_0.2.0_darwin_amd64.dmg" ] || fail "OBELO_DARWIN_ARCH=amd64 dmg not created"

# 8d. Explicit 4th [arch] argument takes precedence over OBELO_DARWIN_ARCH and filename.
OBELO_DARWIN_ARCH=arm64 \
CREATE_DMG="$tmpdir/fake-create-dmg" \
OBELO_MACOS_WRAPPER_BIN="$real_wrapper_x86_64" \
  "$pkg_script" 0.2.0 "$mock_tar" "$tmpdir/out-amd64-precedence" amd64
[ -f "$tmpdir/out-amd64-precedence/obelo_0.2.0_darwin_amd64.dmg" ] || fail "explicit 4th arg did not override env/filename"

echo "PASS: all package-macos-dmg.sh checks succeeded"
