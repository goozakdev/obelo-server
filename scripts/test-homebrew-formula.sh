#!/bin/sh
# Self-test for scripts/render-homebrew-formula.sh and packaging/homebrew/obelo.rb.tmpl.
#
# Verifies POSIX shell syntax, rendered Ruby syntax (ruby -wc), expected substitutions
# for both arm64 and amd64, 3-arg stdout and 4-arg atomic file output, and error
# handling for invalid arguments.
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
render="$script_dir/render-homebrew-formula.sh"
arm64_sha="0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
arm64_upper="0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF"
amd64_sha="fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
amd64_upper="FEDCBA9876543210FEDCBA9876543210FEDCBA9876543210FEDCBA9876543210"

tmpdir=$(mktemp -d)
trap 'rm -rf -- "$tmpdir"' EXIT INT TERM

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

expect_fail() {
  desc=$1
  shift
  if "$@" >/dev/null 2>&1; then
    fail "$desc (expected failure, got exit 0)"
  fi
}

# 1. Shell syntax check.
sh -n "$render"

# 2. Valid 4-arg render (plain version, distinct arm64 & amd64 sha256s).
out1="$tmpdir/sub/obelo.rb"
"$render" 0.2.0 "$arm64_sha" "$amd64_sha" "$out1"
ruby -wc "$out1" >/dev/null

grep -Fq 'version "0.2.0"' "$out1" \
  || fail "rendered version mismatch"
grep -Fq 'license "AGPL-3.0-only"' "$out1" \
  || fail "rendered license mismatch"
grep -Fq 'on_macos do' "$out1" \
  || fail "missing on_macos block"
grep -Fq 'on_arm do' "$out1" \
  || fail "missing on_arm block"
grep -Fq 'on_intel do' "$out1" \
  || fail "missing on_intel block"
grep -Fq 'url "https://github.com/goozakdev/obelo-server/releases/download/v0.2.0/obelo_0.2.0_darwin_arm64.tar.gz"' "$out1" \
  || fail "rendered arm64 URL mismatch"
grep -Fq "sha256 \"$arm64_sha\"" "$out1" \
  || fail "rendered arm64 sha256 mismatch"
grep -Fq 'url "https://github.com/goozakdev/obelo-server/releases/download/v0.2.0/obelo_0.2.0_darwin_amd64.tar.gz"' "$out1" \
  || fail "rendered amd64 URL mismatch"
grep -Fq "sha256 \"$amd64_sha\"" "$out1" \
  || fail "rendered amd64 sha256 mismatch"
grep -Fq 'depends_on :macos' "$out1" \
  || fail "missing depends_on :macos"
grep -Fq 'depends_on "ffmpeg"' "$out1" \
  || fail "missing depends_on \"ffmpeg\""
if grep -Fq 'depends_on arch: :arm64' "$out1"; then
  fail "formula must not restrict depends_on arch: :arm64"
fi
grep -Fq 'bin.install "obelo"' "$out1" \
  || fail "missing bin.install \"obelo\""
if grep -Eq 'bin\.install.*ff(mpeg|probe)' "$out1"; then
  fail "formula must not install bundled ffmpeg/ffprobe into bin/"
fi
if grep -Fq '{{' "$out1" || grep -Fq '}}' "$out1"; then
  fail "unreplaced template tokens found"
fi

# Verify arm64 URL+SHA live inside on_arm and amd64 URL+SHA live inside on_intel.
awk '
  /on_arm do/ { block = "arm"; next }
  /on_intel do/ { block = "intel"; next }
  /^[[:space:]]*end$/ { if (block != "") block = ""; next }
  block == "arm" && /darwin_arm64\.tar\.gz/ { arm_url = 1 }
  block == "arm" && index($0, arm_sha) > 0 { arm_ok = 1 }
  block == "intel" && /darwin_amd64\.tar\.gz/ { intel_url = 1 }
  block == "intel" && index($0, intel_sha) > 0 { intel_ok = 1 }
  END { exit !(arm_url && arm_ok && intel_url && intel_ok) }
' arm_sha="$arm64_sha" intel_sha="$amd64_sha" "$out1" \
  || fail "arm64/amd64 URLs or SHA-256s are not in their matching on_arm/on_intel blocks"

# 3. Valid 3-arg render (writes identical formula to stdout).
out_stdout="$tmpdir/obelo-stdout.rb"
"$render" 0.2.0 "$arm64_sha" "$amd64_sha" > "$out_stdout"
ruby -wc "$out_stdout" >/dev/null
cmp -s "$out1" "$out_stdout" || fail "3-arg stdout render differed from 4-arg file render"

# 4. Leading "v" stripped and uppercase sha256s normalized to lowercase.
out2="$tmpdir/obelo-v.rb"
"$render" v0.2.0 "$arm64_upper" "$amd64_upper" "$out2"
cmp -s "$out1" "$out2" || fail "v-prefixed / uppercase sha256 output differed from canonical render"

# 5. Pre-release version works cleanly for both architectures.
out3="$tmpdir/obelo-rc.rb"
"$render" v1.0.0-rc.1 "$arm64_sha" "$amd64_sha" "$out3"
ruby -wc "$out3" >/dev/null
grep -Fq 'version "1.0.0-rc.1"' "$out3" \
  || fail "pre-release version mismatch"
grep -Fq 'v1.0.0-rc.1/obelo_1.0.0-rc.1_darwin_arm64.tar.gz' "$out3" \
  || fail "pre-release arm64 URL mismatch"
grep -Fq 'v1.0.0-rc.1/obelo_1.0.0-rc.1_darwin_amd64.tar.gz' "$out3" \
  || fail "pre-release amd64 URL mismatch"

# 6. Error handling tests.
expect_fail "no args" "$render"
expect_fail "1 arg" "$render" 0.2.0
expect_fail "too few args (2 args)" "$render" 0.2.0 "$arm64_sha"
expect_fail "too many args (5 args)" "$render" 0.2.0 "$arm64_sha" "$amd64_sha" "$tmpdir/x.rb" extra
expect_fail "empty version" "$render" "" "$arm64_sha" "$amd64_sha" "$tmpdir/e1.rb"
expect_fail "only v version" "$render" "v" "$arm64_sha" "$amd64_sha" "$tmpdir/e2.rb"
expect_fail "non-semver version" "$render" "latest" "$arm64_sha" "$amd64_sha" "$tmpdir/e3.rb"
expect_fail "version with slash" "$render" "0.2.0/evil" "$arm64_sha" "$amd64_sha" "$tmpdir/e4.rb"
expect_fail "version with space" "$render" "0.2.0 beta" "$arm64_sha" "$amd64_sha" "$tmpdir/e5.rb"
expect_fail "short arm64 sha256" "$render" 0.2.0 "0123456789abcdef" "$amd64_sha" "$tmpdir/e6.rb"
expect_fail "long arm64 sha256" "$render" 0.2.0 "${arm64_sha}0" "$amd64_sha" "$tmpdir/e7.rb"
expect_fail "non-hex arm64 sha256" "$render" 0.2.0 "g123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" "$amd64_sha" "$tmpdir/e8.rb"
expect_fail "short amd64 sha256" "$render" 0.2.0 "$arm64_sha" "fedcba9876543210" "$tmpdir/e9.rb"
expect_fail "long amd64 sha256" "$render" 0.2.0 "$arm64_sha" "${amd64_sha}0" "$tmpdir/e10.rb"
expect_fail "non-hex amd64 sha256" "$render" 0.2.0 "$arm64_sha" "z123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" "$tmpdir/e11.rb"
expect_fail "empty out-path" "$render" 0.2.0 "$arm64_sha" "$amd64_sha" ""

echo "PASS: render-homebrew-formula.sh and obelo.rb.tmpl checks succeeded"
