#!/bin/sh
# Self-test for scripts/render-homebrew-formula.sh and packaging/homebrew/obelo.rb.tmpl.
#
# Verifies POSIX shell syntax, rendered Ruby syntax, expected substitutions,
# atomic output, and error handling for invalid arguments.
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
render="$script_dir/render-homebrew-formula.sh"
sample_sha="0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
upper_sha="0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF"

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

# 2. Valid render (plain version).
out1="$tmpdir/sub/obelo.rb"
"$render" 0.2.0 "$sample_sha" "$out1"
ruby -c "$out1" >/dev/null

grep -Fq 'url "https://github.com/goozakdev/obelo-server/releases/download/v0.2.0/obelo_0.2.0_darwin_arm64.tar.gz"' "$out1" \
  || fail "rendered URL mismatch"
grep -Fq "sha256 \"$sample_sha\"" "$out1" \
  || fail "rendered sha256 mismatch"
grep -Fq 'license "AGPL-3.0-only"' "$out1" \
  || fail "rendered license mismatch"
grep -Fq 'bin.install "obelo"' "$out1" \
  || fail "missing bin.install \"obelo\""
if grep -Eq 'bin\.install.*ff(mpeg|probe)' "$out1"; then
  fail "formula must not install bundled ffmpeg/ffprobe into bin/"
fi
if grep -Fq '{{' "$out1" || grep -Fq '}}' "$out1"; then
  fail "unreplaced template tokens found"
fi

# 3. Leading "v" stripped and uppercase sha256 normalized to lowercase.
out2="$tmpdir/obelo-v.rb"
"$render" v0.2.0 "$upper_sha" "$out2"
cmp -s "$out1" "$out2" || fail "v-prefixed / uppercase sha256 output differed from canonical render"

# 4. Pre-release version works cleanly.
out3="$tmpdir/obelo-rc.rb"
"$render" v1.0.0-rc.1 "$sample_sha" "$out3"
ruby -c "$out3" >/dev/null
grep -Fq 'v1.0.0-rc.1/obelo_1.0.0-rc.1_darwin_arm64.tar.gz' "$out3" \
  || fail "pre-release URL mismatch"

# 5. Error handling tests.
expect_fail "no args" "$render"
expect_fail "too few args" "$render" 0.2.0 "$sample_sha"
expect_fail "too many args" "$render" 0.2.0 "$sample_sha" "$tmpdir/x.rb" extra
expect_fail "empty version" "$render" "" "$sample_sha" "$tmpdir/e1.rb"
expect_fail "only v version" "$render" "v" "$sample_sha" "$tmpdir/e2.rb"
expect_fail "non-semver version" "$render" "latest" "$sample_sha" "$tmpdir/e3.rb"
expect_fail "version with slash" "$render" "0.2.0/evil" "$sample_sha" "$tmpdir/e4.rb"
expect_fail "version with space" "$render" "0.2.0 beta" "$sample_sha" "$tmpdir/e5.rb"
expect_fail "short sha256" "$render" 0.2.0 "0123456789abcdef" "$tmpdir/e6.rb"
expect_fail "long sha256" "$render" 0.2.0 "${sample_sha}0" "$tmpdir/e7.rb"
expect_fail "non-hex sha256" "$render" 0.2.0 "g123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" "$tmpdir/e8.rb"
expect_fail "empty out-file" "$render" 0.2.0 "$sample_sha" ""

echo "PASS: render-homebrew-formula.sh and obelo.rb.tmpl checks succeeded"
