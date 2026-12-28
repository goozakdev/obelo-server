#!/bin/sh
# Self-test suite for scripts/install.sh.
# Exercises syntax, OS/arch detection, SHA256 verification, wget fallback,
# non-root install, FFmpeg warnings, systemd install/upgrade/uninstall,
# OpenRC (Alpine BusyBox) install/container-guard/upgrade/uninstall, and piped sh.
set -eu

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
INSTALL_SH="${SCRIPT_DIR}/install.sh"

PASS_COUNT=0
FAIL_COUNT=0

TMP_ROOT=$(mktemp -d)
trap 'rm -rf "$TMP_ROOT"' EXIT INT TERM HUP

pass() {
    PASS_COUNT=$((PASS_COUNT + 1))
    printf '  PASS: %s\n' "$1"
}

fail() {
    FAIL_COUNT=$((FAIL_COUNT + 1))
    printf '  FAIL: %s\n' "$1" >&2
}

assert_eq() {
    _actual=$1
    _expected=$2
    _msg=$3
    if [ "$_actual" = "$_expected" ]; then
        pass "$_msg"
    else
        fail "$_msg (expected: '${_expected}', actual: '${_actual}')"
    fi
}

assert_contains() {
    _haystack=$1
    _needle=$2
    _msg=$3
    case "$_haystack" in
        *"$_needle"*)
            pass "$_msg"
            ;;
        *)
            fail "$_msg (missing substring: '${_needle}')"
            ;;
    esac
}

assert_not_contains() {
    _haystack=$1
    _needle=$2
    _msg=$3
    case "$_haystack" in
        *"$_needle"*)
            fail "$_msg (unexpected substring: '${_needle}')"
            ;;
        *)
            pass "$_msg"
            ;;
    esac
}

compute_sha256() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{ print $1 }'
    else
        shasum -a 256 "$1" | awk '{ print $1 }'
    fi
}

# Build a fake release directory with tarballs for amd64 and arm64 + SHA256SUMS.
make_mock_release() {
    _rel_dir=$1
    _ver=$2
    mkdir -p "$_rel_dir"
    : > "${_rel_dir}/SHA256SUMS"

    for _a in amd64 arm64; do
        _pkg_name="obelo_${_ver}_linux_${_a}"
        _stage="${TMP_ROOT}/stage_${_ver}_${_a}"
        rm -rf "$_stage"
        mkdir -p "${_stage}/${_pkg_name}"
        cat > "${_stage}/${_pkg_name}/obelo" <<EOF
#!/bin/sh
echo "obelo ${_ver} linux/${_a}"
EOF
        chmod 755 "${_stage}/${_pkg_name}/obelo"
        printf 'MIT\n' > "${_stage}/${_pkg_name}/LICENSE"
        printf '# Obelo\n' > "${_stage}/${_pkg_name}/README.md"

        tar -C "$_stage" -czf "${_rel_dir}/${_pkg_name}.tar.gz" "$_pkg_name"
        _sum=$(compute_sha256 "${_rel_dir}/${_pkg_name}.tar.gz")
        printf '%s  %s.tar.gz\n' "$_sum" "$_pkg_name" >> "${_rel_dir}/SHA256SUMS"
    done
}

# Create a clean PATH directory containing symlinks to real core utilities plus mocks.
setup_mock_env() {
    _env_dir=$1
    _os_val=$2
    _arch_val=$3
    _uid_val=$4
    _with_curl=$5
    _with_ffmpeg=$6

    _bin="${_env_dir}/bin"
    rm -rf "$_bin"
    mkdir -p "$_bin"

    # Link required standard utilities so we can control curl/wget/ffmpeg/id/uname precisely.
    for _cmd in sh dash bash awk sed grep tr head tail cut cat cp mv rm mkdir chmod tar gzip gunzip mktemp shasum sha256sum env dirname basename touch; do
        _real=$(command -v "$_cmd" 2>/dev/null || true)
        if [ -n "$_real" ] && [ -x "$_real" ]; then
            ln -sf "$_real" "${_bin}/${_cmd}"
        fi
    done

    if [ "$_with_curl" = "1" ]; then
        _real_curl=$(command -v curl 2>/dev/null || true)
        if [ -n "$_real_curl" ]; then
            ln -sf "$_real_curl" "${_bin}/curl"
        fi
    else
        # Provide a minimal wget stub (file:// is handled via cp in wget branch; http isn't needed offline).
        cat > "${_bin}/wget" <<'EOF'
#!/bin/sh
exit 1
EOF
        chmod 755 "${_bin}/wget"
    fi

    if [ "$_with_ffmpeg" = "1" ]; then
        cat > "${_bin}/ffmpeg" <<'EOF'
#!/bin/sh
exit 0
EOF
        cat > "${_bin}/ffprobe" <<'EOF'
#!/bin/sh
exit 0
EOF
        chmod 755 "${_bin}/ffmpeg" "${_bin}/ffprobe"
    fi

    cat > "${_bin}/uname" <<EOF
#!/bin/sh
case "\${1:-}" in
    -s) echo "${_os_val}" ;;
    -m) echo "${_arch_val}" ;;
    *)  echo "${_os_val}" ;;
esac
EOF
    chmod 755 "${_bin}/uname"

    cat > "${_bin}/id" <<EOF
#!/bin/sh
if [ "\${1:-}" = "-u" ]; then
    echo "${_uid_val}"
    exit 0
fi
exit 1
EOF
    chmod 755 "${_bin}/id"
}

run_shell="${TEST_SHELL:-/bin/sh}"
if command -v dash >/dev/null 2>&1 && [ -z "${TEST_SHELL:-}" ]; then
    run_shell=$(command -v dash)
fi

printf 'Running install.sh tests (shell: %s)\n' "$run_shell"

# ---------------------------------------------------------------------------
# 1. Syntax & static checks
# ---------------------------------------------------------------------------
printf '\n[1] Syntax checks\n'
if sh -n "$INSTALL_SH"; then pass "sh -n passes"; else fail "sh -n failed"; fi
if command -v dash >/dev/null 2>&1; then
    if dash -n "$INSTALL_SH"; then pass "dash -n passes"; else fail "dash -n failed"; fi
fi
if command -v bash >/dev/null 2>&1; then
    if bash -n "$INSTALL_SH"; then pass "bash -n passes"; else fail "bash -n failed"; fi
fi
if command -v shellcheck >/dev/null 2>&1; then
    if shellcheck -s sh "$INSTALL_SH"; then pass "shellcheck -s sh passes"; else fail "shellcheck failed"; fi
fi

# ---------------------------------------------------------------------------
# 2. Help & CLI flag validation
# ---------------------------------------------------------------------------
printf '\n[2] Help & CLI validation\n'
out=$("$run_shell" "$INSTALL_SH" --help)
assert_contains "$out" "OBELO_DOWNLOAD_BASE_URL" "--help documents OBELO_DOWNLOAD_BASE_URL"
assert_contains "$out" "--uninstall" "--help documents --uninstall"

set +e
out=$("$run_shell" "$INSTALL_SH" --bogus-flag 2>&1)
rc=$?
set -e
assert_eq "$rc" "2" "unknown flag exits with code 2"

set +e
out=$("$run_shell" "$INSTALL_SH" --version 2>&1)
rc=$?
set -e
assert_eq "$rc" "2" "--version without value exits with code 2"

# ---------------------------------------------------------------------------
# 3. OS & Architecture detection
# ---------------------------------------------------------------------------
printf '\n[3] OS & architecture detection\n'
env3="${TMP_ROOT}/env3"
setup_mock_env "$env3" "Darwin" "arm64" "1000" "1" "1"
set +e
out=$(PATH="${env3}/bin" "$run_shell" "$INSTALL_SH" --version v1.0.0 2>&1)
rc=$?
set -e
assert_eq "$rc" "1" "Darwin rejected with exit 1"
assert_contains "$out" ".dmg" "Darwin error mentions .dmg"
assert_contains "$out" "Homebrew" "Darwin error mentions Homebrew"

env3b="${TMP_ROOT}/env3b"
setup_mock_env "$env3b" "Linux" "riscv64" "1000" "1" "1"
set +e
out=$(PATH="${env3b}/bin" "$run_shell" "$INSTALL_SH" --version v1.0.0 2>&1)
rc=$?
set -e
assert_eq "$rc" "1" "Unsupported arch riscv64 rejected with exit 1"
assert_contains "$out" "Unsupported Linux architecture" "Unsupported arch error message"

# ---------------------------------------------------------------------------
# Prepare mock releases v1.0.0 and v2.0.0
# ---------------------------------------------------------------------------
REL_V1="${TMP_ROOT}/rel_v1"
REL_V2="${TMP_ROOT}/rel_v2"
make_mock_release "$REL_V1" "1.0.0"
make_mock_release "$REL_V2" "2.0.0"

# ---------------------------------------------------------------------------
# 4. Checksum verification (mismatch & missing entry)
# ---------------------------------------------------------------------------
printf '\n[4] Checksum verification\n'
REL_BAD="${TMP_ROOT}/rel_bad"
cp -rf "$REL_V1" "$REL_BAD"
awk '{ print "0000000000000000000000000000000000000000000000000000000000000000  " $2 }' "${REL_V1}/SHA256SUMS" > "${REL_BAD}/SHA256SUMS"

env4="${TMP_ROOT}/env4"
setup_mock_env "$env4" "Linux" "x86_64" "1000" "1" "1"
inst4="${TMP_ROOT}/inst4"

set +e
out=$(PATH="${env4}/bin" OBELO_DOWNLOAD_BASE_URL="file://${REL_BAD}" \
    "$run_shell" "$INSTALL_SH" --version v1.0.0 --install-dir "$inst4" 2>&1)
rc=$?
set -e
assert_eq "$rc" "1" "Checksum mismatch exits with code 1"
assert_contains "$out" "checksum verification FAILED" "Checksum mismatch prints loud error"
if [ ! -e "${inst4}/obelo" ]; then pass "Checksum mismatch leaves no binary installed"; else fail "Binary installed despite bad checksum"; fi

REL_MISSING="${TMP_ROOT}/rel_missing"
cp -rf "$REL_V1" "$REL_MISSING"
grep -v "linux_amd64" "${REL_V1}/SHA256SUMS" > "${REL_MISSING}/SHA256SUMS"
set +e
out=$(PATH="${env4}/bin" OBELO_DOWNLOAD_BASE_URL="file://${REL_MISSING}" \
    "$run_shell" "$INSTALL_SH" --version v1.0.0 --install-dir "$inst4" 2>&1)
rc=$?
set -e
assert_eq "$rc" "1" "Missing SHA256SUMS entry exits with code 1"
assert_contains "$out" "not found in SHA256SUMS" "Missing entry error message"

# ---------------------------------------------------------------------------
# 5. Non-root install (amd64 & arm64, wget fallback, FFmpeg warning, piped sh)
# ---------------------------------------------------------------------------
printf '\n[5] Non-root install, arch mapping, wget fallback, FFmpeg warning\n'
env5="${TMP_ROOT}/env5"
setup_mock_env "$env5" "Linux" "aarch64" "1000" "0" "0"
inst5="${TMP_ROOT}/inst5"

out=$(PATH="${env5}/bin" OBELO_DOWNLOAD_BASE_URL="file://${REL_V1}" \
    OBELO_VERSION="1.0.0" INSTALL_DIR="$inst5" \
    "$run_shell" "$INSTALL_SH" 2>&1)
bin_out=$("${inst5}/obelo")
assert_eq "$bin_out" "obelo 1.0.0 linux/arm64" "aarch64 maps to arm64 and installs via wget/file fallback"
assert_contains "$out" "ffmpeg and ffprobe not found" "Missing ffmpeg/ffprobe prints prominent warning"
assert_contains "$out" "pacman -S ffmpeg" "FFmpeg warning includes Arch hint"
assert_contains "$out" "apk add ffmpeg" "FFmpeg warning includes Alpine hint"
assert_contains "$out" "apt install -y ffmpeg" "FFmpeg warning includes Debian/Ubuntu hint"
assert_contains "$out" "dnf install -y ffmpeg-free" "FFmpeg warning includes Fedora hint"
assert_contains "$out" "OBELO_DATA_DIR=" "Non-root install prints manual startup instructions"

# Piped execution test (curl | sh -s -- ...) with ffmpeg present (no warning)
env5b="${TMP_ROOT}/env5b"
setup_mock_env "$env5b" "Linux" "x86_64" "1000" "1" "1"
inst5b="${TMP_ROOT}/inst5b"
out=$(PATH="${env5b}/bin" OBELO_DOWNLOAD_BASE_URL="file://${REL_V1}" \
    "$run_shell" -s -- --version=v1.0.0 --install-dir="$inst5b" --no-service < "$INSTALL_SH" 2>&1)
bin_out=$("${inst5b}/obelo")
assert_eq "$bin_out" "obelo 1.0.0 linux/amd64" "Piped sh -s -- installs linux/amd64 binary"
assert_not_contains "$out" "not found on PATH" "No FFmpeg warning when ffmpeg & ffprobe are present"

# ---------------------------------------------------------------------------
# 6. Root + systemd install, upgrade preserving obelo.env, and --uninstall
# ---------------------------------------------------------------------------
printf '\n[6] Root + systemd install, upgrade preserving obelo.env, uninstall\n'
env6="${TMP_ROOT}/env6"
sys6="${TMP_ROOT}/sysroot6"
inst6="${TMP_ROOT}/inst6"
log6="${TMP_ROOT}/systemd_calls.log"
state6="${TMP_ROOT}/systemd_active"
setup_mock_env "$env6" "Linux" "x86_64" "0" "1" "1"

mkdir -p "${sys6}/run/systemd/system" "${sys6}/etc"
printf 'render:x:992:\nvideo:x:44:\n' > "${sys6}/etc/group"
: > "${sys6}/etc/passwd"
: > "$log6"

cat > "${env6}/bin/groupadd" <<EOF
#!/bin/sh
echo "groupadd \$*" >> "${log6}"
echo "obelo:x:999:" >> "${sys6}/etc/group"
EOF
cat > "${env6}/bin/useradd" <<EOF
#!/bin/sh
echo "useradd \$*" >> "${log6}"
echo "obelo:x:999:999::/var/lib/obelo:/usr/sbin/nologin" >> "${sys6}/etc/passwd"
EOF
cat > "${env6}/bin/usermod" <<EOF
#!/bin/sh
echo "usermod \$*" >> "${log6}"
EOF
cat > "${env6}/bin/chown" <<EOF
#!/bin/sh
echo "chown \$*" >> "${log6}"
EOF
cat > "${env6}/bin/systemctl" <<EOF
#!/bin/sh
echo "systemctl \$*" >> "${log6}"
case "\${1:-}" in
    is-active)
        [ -f "${state6}" ]
        exit \$?
        ;;
    start|restart)
        : > "${state6}"
        ;;
    stop)
        rm -f "${state6}"
        ;;
esac
exit 0
EOF
chmod 755 "${env6}/bin/groupadd" "${env6}/bin/useradd" "${env6}/bin/usermod" "${env6}/bin/chown" "${env6}/bin/systemctl"

# Fresh install v1.0.0
out=$(PATH="${env6}/bin" OBELO_SYSROOT="$sys6" OBELO_DOWNLOAD_BASE_URL="file://${REL_V1}" \
    "$run_shell" "$INSTALL_SH" --version v1.0.0 --install-dir "$inst6" 2>&1)

assert_eq "$("${inst6}/obelo")" "obelo 1.0.0 linux/amd64" "systemd install wrote v1.0.0 binary"
calls=$(cat "$log6")
assert_contains "$calls" "groupadd --system obelo" "systemd created obelo system group"
assert_contains "$calls" "useradd --system --gid obelo" "systemd created obelo system user"
assert_contains "$calls" "usermod -aG render obelo" "systemd added obelo to render group"
assert_contains "$calls" "usermod -aG video obelo" "systemd added obelo to video group"
assert_contains "$calls" "chown obelo:obelo ${sys6}/var/lib/obelo" "systemd chowned /var/lib/obelo"
assert_contains "$calls" "chown root:obelo ${sys6}/etc/obelo/obelo.env" "systemd chowned obelo.env to root:obelo"
assert_contains "$calls" "systemctl daemon-reload" "systemd called daemon-reload"
assert_contains "$calls" "systemctl enable obelo.service" "systemd enabled obelo.service"
assert_contains "$calls" "systemctl restart obelo.service" "systemd started obelo.service"

unit_body=$(cat "${sys6}/etc/systemd/system/obelo.service")
assert_contains "$unit_body" "ExecStart=${inst6}/obelo" "unit ExecStart matches INSTALL_DIR"
assert_contains "$unit_body" "User=obelo" "unit sets User=obelo"
assert_contains "$unit_body" "Group=obelo" "unit sets Group=obelo"
assert_contains "$unit_body" "WorkingDirectory=/var/lib/obelo" "unit sets WorkingDirectory"
assert_contains "$unit_body" "Environment=OBELO_DATA_DIR=/var/lib/obelo" "unit sets OBELO_DATA_DIR"
assert_contains "$unit_body" "Environment=OBELO_ENV_FILE=/etc/obelo/obelo.env" "unit sets OBELO_ENV_FILE"
assert_contains "$unit_body" "EnvironmentFile=-/etc/obelo/obelo.env" "unit sets EnvironmentFile"
assert_contains "$unit_body" "Restart=on-failure" "unit sets Restart=on-failure"
assert_contains "$unit_body" "RestartSec=5" "unit sets RestartSec=5"
assert_contains "$unit_body" "TimeoutStopSec=15" "unit sets TimeoutStopSec=15"

# Customize obelo.env & upgrade to v2.0.0 while service is active
printf 'OBELO_LISTEN_ADDR=:9090\n# custom user setting\n' > "${sys6}/etc/obelo/obelo.env"
printf 'existing-db' > "${sys6}/var/lib/obelo/obelo.db"
: > "$log6"

out=$(PATH="${env6}/bin" OBELO_SYSROOT="$sys6" OBELO_DOWNLOAD_BASE_URL="file://${REL_V2}" \
    "$run_shell" "$INSTALL_SH" --version v2.0.0 --install-dir "$inst6" 2>&1)

assert_eq "$("${inst6}/obelo")" "obelo 2.0.0 linux/amd64" "systemd upgrade replaced binary with v2.0.0"
assert_contains "$(cat "${sys6}/etc/obelo/obelo.env")" "OBELO_LISTEN_ADDR=:9090" "systemd upgrade preserved existing obelo.env"
upgrade_calls=$(cat "$log6")
assert_contains "$upgrade_calls" "systemctl stop obelo.service" "systemd upgrade stopped running service before replace"
assert_contains "$upgrade_calls" "systemctl start obelo.service" "systemd upgrade started service after replace"
assert_not_contains "$upgrade_calls" "useradd" "systemd upgrade did not recreate existing obelo user"

# Uninstall systemd
: > "$log6"
out=$(PATH="${env6}/bin" OBELO_SYSROOT="$sys6" \
    "$run_shell" "$INSTALL_SH" --uninstall --install-dir "$inst6" 2>&1)
uninstall_calls=$(cat "$log6")
assert_contains "$uninstall_calls" "systemctl stop obelo.service" "uninstall stopped obelo.service"
assert_contains "$uninstall_calls" "systemctl disable obelo.service" "uninstall disabled obelo.service"
assert_contains "$uninstall_calls" "systemctl daemon-reload" "uninstall ran daemon-reload"
if [ ! -e "${sys6}/etc/systemd/system/obelo.service" ]; then pass "uninstall removed obelo.service"; else fail "obelo.service still exists"; fi
if [ ! -e "${inst6}/obelo" ]; then pass "uninstall removed binary"; else fail "binary still exists"; fi
if [ -f "${sys6}/var/lib/obelo/obelo.db" ]; then pass "uninstall preserved /var/lib/obelo"; else fail "/var/lib/obelo was removed"; fi
if [ -f "${sys6}/etc/obelo/obelo.env" ]; then pass "uninstall preserved /etc/obelo/obelo.env"; else fail "/etc/obelo/obelo.env was removed"; fi
assert_contains "$out" "/var/lib/obelo" "uninstall output notes preserved data directory"
assert_contains "$out" "/etc/obelo" "uninstall output notes preserved config directory"

# ---------------------------------------------------------------------------
# 7. Root + OpenRC (Alpine BusyBox) install, container guard, upgrade, uninstall
# ---------------------------------------------------------------------------
printf '\n[7] Root + OpenRC (Alpine BusyBox) install, container guard, upgrade, uninstall\n'
env7="${TMP_ROOT}/env7"
sys7="${TMP_ROOT}/sysroot7"
inst7="${TMP_ROOT}/inst7"
log7="${TMP_ROOT}/openrc_calls.log"
state7="${TMP_ROOT}/openrc_active"
setup_mock_env "$env7" "Linux" "arm64" "0" "0" "1"

mkdir -p "${sys7}/etc/init.d"
printf 'render:x:992:\nvideo:x:44:\n' > "${sys7}/etc/group"
: > "${sys7}/etc/passwd"
: > "$log7"

# BusyBox-style addgroup / adduser ONLY (no groupadd/useradd/usermod)
cat > "${env7}/bin/addgroup" <<EOF
#!/bin/sh
echo "addgroup \$*" >> "${log7}"
if [ "\${1:-}" = "-S" ]; then
    echo "\${2}:x:999:" >> "${sys7}/etc/group"
fi
EOF
cat > "${env7}/bin/adduser" <<EOF
#!/bin/sh
echo "adduser \$*" >> "${log7}"
echo "obelo:x:999:999::/var/lib/obelo:/sbin/nologin" >> "${sys7}/etc/passwd"
EOF
cat > "${env7}/bin/chown" <<EOF
#!/bin/sh
echo "chown \$*" >> "${log7}"
EOF
cat > "${env7}/bin/rc-update" <<EOF
#!/bin/sh
echo "rc-update \$*" >> "${log7}"
EOF
cat > "${env7}/bin/rc-service" <<EOF
#!/bin/sh
echo "rc-service \$*" >> "${log7}"
case "\${2:-}" in
    status)
        [ -f "${state7}" ]
        exit \$?
        ;;
    start|restart)
        : > "${state7}"
        ;;
    stop)
        rm -f "${state7}"
        ;;
esac
exit 0
EOF
chmod 755 "${env7}/bin/addgroup" "${env7}/bin/adduser" "${env7}/bin/chown" "${env7}/bin/rc-update" "${env7}/bin/rc-service"

# 7a. Container mode (NO /run/openrc/softlevel)
out=$(PATH="${env7}/bin" OBELO_SYSROOT="$sys7" OBELO_DOWNLOAD_BASE_URL="file://${REL_V1}" \
    "$run_shell" "$INSTALL_SH" --version v1.0.0 --install-dir "$inst7" 2>&1)

assert_eq "$("${inst7}/obelo")" "obelo 1.0.0 linux/arm64" "OpenRC container install wrote v1.0.0 arm64 binary"
calls7=$(cat "$log7")
assert_contains "$calls7" "addgroup -S obelo" "OpenRC used BusyBox addgroup -S"
assert_contains "$calls7" "adduser -S -D -H -h /var/lib/obelo" "OpenRC used BusyBox adduser -S"
assert_contains "$calls7" "addgroup obelo render" "OpenRC added obelo to render via BusyBox addgroup"
assert_contains "$calls7" "addgroup obelo video" "OpenRC added obelo to video via BusyBox addgroup"
assert_contains "$calls7" "rc-update add obelo default" "OpenRC enabled obelo in default runlevel"
assert_not_contains "$calls7" "rc-service obelo start" "OpenRC skipped starting inside container without softlevel"
assert_not_contains "$calls7" "rc-service obelo restart" "OpenRC skipped restarting inside container without softlevel"

if [ -x "${sys7}/etc/init.d/obelo" ]; then pass "/etc/init.d/obelo is executable"; else fail "/etc/init.d/obelo missing or not executable"; fi
if sh -n "${sys7}/etc/init.d/obelo"; then pass "/etc/init.d/obelo passes sh -n syntax check"; else fail "/etc/init.d/obelo syntax error"; fi
init_body=$(cat "${sys7}/etc/init.d/obelo")
assert_contains "$init_body" "command=\"${inst7}/obelo\"" "OpenRC script points to INSTALL_DIR/obelo"
assert_contains "$init_body" "command_user=\"obelo:obelo\"" "OpenRC script runs as obelo:obelo"
assert_contains "$init_body" "supervise-daemon" "OpenRC script uses supervise-daemon"
assert_contains "$init_body" "/var/log/obelo.log" "OpenRC script logs to /var/log/obelo.log"
assert_contains "$init_body" "OBELO_DATA_DIR:=/var/lib/obelo" "OpenRC script exports OBELO_DATA_DIR"
assert_contains "$init_body" "OBELO_ENV_FILE:=/etc/obelo/obelo.env" "OpenRC script exports OBELO_ENV_FILE"

# 7b. Active OpenRC upgrade preserving obelo.env
mkdir -p "${sys7}/run/openrc"
: > "${sys7}/run/openrc/softlevel"
: > "${state7}"
printf 'OBELO_SERVER_NAME=AlpineBox\n' > "${sys7}/etc/obelo/obelo.env"
: > "$log7"

out=$(PATH="${env7}/bin" OBELO_SYSROOT="$sys7" OBELO_DOWNLOAD_BASE_URL="file://${REL_V2}" \
    "$run_shell" "$INSTALL_SH" --version v2.0.0 --install-dir "$inst7" 2>&1)
calls7b=$(cat "$log7")
assert_eq "$("${inst7}/obelo")" "obelo 2.0.0 linux/arm64" "OpenRC upgrade replaced binary with v2.0.0"
assert_contains "$(cat "${sys7}/etc/obelo/obelo.env")" "OBELO_SERVER_NAME=AlpineBox" "OpenRC upgrade preserved obelo.env"
assert_contains "$calls7b" "rc-service obelo stop" "OpenRC upgrade stopped active service"
assert_contains "$calls7b" "rc-service obelo start" "OpenRC upgrade restarted active service"

# 7c. OpenRC uninstall
: > "$log7"
out=$(PATH="${env7}/bin" OBELO_SYSROOT="$sys7" \
    "$run_shell" "$INSTALL_SH" --uninstall --install-dir "$inst7" 2>&1)
calls7c=$(cat "$log7")
assert_contains "$calls7c" "rc-service obelo stop" "OpenRC uninstall stopped service"
assert_contains "$calls7c" "rc-update del obelo default" "OpenRC uninstall removed from default runlevel"
if [ ! -e "${sys7}/etc/init.d/obelo" ]; then pass "OpenRC uninstall removed /etc/init.d/obelo"; else fail "/etc/init.d/obelo still exists"; fi
if [ ! -e "${inst7}/obelo" ]; then pass "OpenRC uninstall removed binary"; else fail "binary still exists"; fi
if [ -f "${sys7}/etc/obelo/obelo.env" ]; then pass "OpenRC uninstall preserved /etc/obelo/obelo.env"; else fail "obelo.env removed"; fi

printf '\n========================================\n'
printf 'Summary: %d passed, %d failed\n' "$PASS_COUNT" "$FAIL_COUNT"
printf '========================================\n'

[ "$FAIL_COUNT" -eq 0 ]
