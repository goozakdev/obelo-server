#!/bin/sh
# Sign and notarize the darwin release binaries with rcodesign (docs/releasing.md).
#
#   usage: scripts/sign-darwin.sh <binary>...
#
# Called by scripts/package-release.sh for goos=darwin with obelo, ffmpeg and ffprobe.
# Every binary is signed (replacing any signature it already carries), then all of them
# go to Apple in ONE notarization submission. ALL FIVE of these are set or
# NONE are:
#   OBELO_APPLE_P12_BASE64         Developer ID Application certificate + key, .p12, base64
#   OBELO_APPLE_P12_PASSWORD       the .p12 password
#   OBELO_APPLE_API_KEY_P8_BASE64  App Store Connect API key (.p8), base64
#   OBELO_APPLE_API_KEY_ID         that key's ID
#   OBELO_APPLE_API_ISSUER_ID      the App Store Connect issuer ID
# None: the binaries are left as they are and this exits 0. Some: it exits non-zero naming
# the missing ones. Secrets go to 0600 files in a temp directory removed on exit, and
# are never echoed. The p12 password and key material are passed by file, not argv.
#
#   RCODESIGN                path to rcodesign (default: rcodesign on PATH)
#   OBELO_APPLE_SKIP_NOTARIZE=1   TEST ONLY: sign but do not submit to Apple (lets the
#                                 signing half be exercised with a self-signed cert)
#
# Signing uses the hardened runtime and Apple's secure timestamp. There is no stapling:
# a bare Mach-O binary cannot carry a ticket, so Gatekeeper checks online on first run.
set -eu

if [ $# -lt 1 ]; then
  echo "usage: $0 <binary>..." >&2
  exit 2
fi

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
  echo "no Apple signing secrets: darwin binaries left as they are"
  exit 0
fi
if [ "$set_count" -ne 5 ]; then
  echo "ERROR: Apple signing secrets are all-or-none; missing:$missing" >&2
  exit 1
fi

rcodesign=${RCODESIGN:-rcodesign}
if ! command -v "$rcodesign" >/dev/null 2>&1; then
  echo "ERROR: Apple signing secrets are set but rcodesign was not found ($rcodesign)" >&2
  exit 1
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM
(
  umask 077
  printf '%s' "$OBELO_APPLE_P12_BASE64" | base64 -d > "$tmp/cert.p12"
  printf '%s' "$OBELO_APPLE_P12_PASSWORD" > "$tmp/p12.pass"
  printf '%s' "$OBELO_APPLE_API_KEY_P8_BASE64" | base64 -d > "$tmp/key.p8"
)

# --for-notarization refuses anything but an Apple-issued Developer ID certificate,
# so a wrong cert fails here, not at Apple. The test-only self-signed path cannot
# satisfy it and omits it.
strict=--for-notarization
[ -z "${OBELO_APPLE_SKIP_NOTARIZE:-}" ] || strict=

for bin in "$@"; do
  "$rcodesign" sign \
    --p12-file "$tmp/cert.p12" \
    --p12-password-file "$tmp/p12.pass" \
    --code-signature-flags runtime \
    $strict \
    "$bin"
done

if [ -n "${OBELO_APPLE_SKIP_NOTARIZE:-}" ]; then
  echo "ok: signed $*; notarization skipped (OBELO_APPLE_SKIP_NOTARIZE)"
  exit 0
fi

# The App Store Connect key as the unified JSON rcodesign reads.
"$rcodesign" encode-app-store-connect-api-key \
  -o "$tmp/api-key.json" "$OBELO_APPLE_API_ISSUER_ID" "$OBELO_APPLE_API_KEY_ID" "$tmp/key.p8"
# Apple's notary service takes a .zip, .dmg or .pkg, never a bare Mach-O (rcodesign
# says "do not know how to notarize" one). The zip only carries the binaries to
# Apple: nothing is stapled, so the signed binaries themselves are what ships.
# Binaries are zipped by base name, so they must share a directory.
command -v zip >/dev/null 2>&1 || { echo "ERROR: zip is needed to submit for notarization" >&2; exit 1; }
for bin in "$@"; do
  ( cd "$(dirname "$bin")" && zip -q "$tmp/notarize.zip" "$(basename "$bin")" )
done
"$rcodesign" notary-submit --api-key-file "$tmp/api-key.json" --wait "$tmp/notarize.zip"
echo "ok: signed and notarized $*"
