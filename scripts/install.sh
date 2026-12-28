#!/bin/sh
# Obelo Media Server — Linux multi-arch installer & uninstaller.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/goozakdev/obelo-server/main/scripts/install.sh | sudo sh
#   curl -fsSL https://raw.githubusercontent.com/goozakdev/obelo-server/main/scripts/install.sh | sudo sh -s -- --version v0.2.0
#
# Strictly POSIX sh (tested with dash, BusyBox ash, and bash).
set -eu

OBELO_REPO="${OBELO_REPO:-goozakdev/obelo-server}"
OBELO_VERSION="${OBELO_VERSION:-}"
INSTALL_DIR="${INSTALL_DIR:-/usr/local/bin}"
OBELO_NO_SERVICE="${OBELO_NO_SERVICE:-0}"
OBELO_DOWNLOAD_BASE_URL="${OBELO_DOWNLOAD_BASE_URL:-}"
# Optional filesystem root prefix for automated tests (empty in production).
OBELO_SYSROOT="${OBELO_SYSROOT:-}"

ACTION="install"
TMP_DIR=""
TMP_BIN=""
DOWNLOADER=""
ARCH=""
VERSION=""
TAG=""
ARCHIVE_NAME=""
WAS_RUNNING_SYSTEMD=0
WAS_RUNNING_OPENRC=0

info() {
    printf '[obelo] %s\n' "$*"
}

warn() {
    printf '[obelo] WARNING: %s\n' "$*" >&2
}

err() {
    printf '[obelo] ERROR: %s\n' "$*" >&2
}

usage() {
    cat <<'EOF'
Obelo Media Server — Linux installer

Usage:
  install.sh [OPTIONS]

Options:
  --version <ver>       Install a specific release (e.g. v0.2.0 or 0.2.0).
                        Defaults to the latest GitHub release.
  --install-dir <dir>   Directory to install the obelo binary into
                        (default: /usr/local/bin).
  --no-service          Install the binary only; skip user, config, and
                        systemd/OpenRC service setup.
  --uninstall           Stop and remove the obelo service and binary while
                        preserving /var/lib/obelo and /etc/obelo.
  -h, --help            Show this help message and exit.

Environment variables:
  OBELO_VERSION            Same as --version
  INSTALL_DIR              Same as --install-dir (default: /usr/local/bin)
  OBELO_NO_SERVICE         Set to 1 to skip service setup
  OBELO_REPO               GitHub repository (default: goozakdev/obelo-server)
  OBELO_DOWNLOAD_BASE_URL  Override base URL for release archives & SHA256SUMS
                           (requires --version / OBELO_VERSION; supports file://)

Examples:
  curl -fsSL https://raw.githubusercontent.com/goozakdev/obelo-server/main/scripts/install.sh | sudo sh
  curl -fsSL https://raw.githubusercontent.com/goozakdev/obelo-server/main/scripts/install.sh | sudo sh -s -- --version v0.2.0
  curl -fsSL https://raw.githubusercontent.com/goozakdev/obelo-server/main/scripts/install.sh | sudo sh -s -- --uninstall
EOF
}

cleanup() {
    if [ -n "$TMP_BIN" ] && [ -e "$TMP_BIN" ]; then
        rm -f "$TMP_BIN"
    fi
    if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
        rm -rf "$TMP_DIR"
    fi
}

on_signal() {
    cleanup
    exit 130
}

trap cleanup EXIT
trap on_signal INT TERM HUP

is_truthy() {
    case "${1:-}" in
        1|true|TRUE|yes|YES|on|ON) return 0 ;;
        *) return 1 ;;
    esac
}

strip_trailing_slash() {
    _val=$1
    while [ "$_val" != "/" ] && [ "$_val" != "${_val%/}" ]; do
        _val=${_val%/}
    done
    printf '%s' "$_val"
}

parse_args() {
    while [ $# -gt 0 ]; do
        case "$1" in
            --version)
                if [ $# -lt 2 ] || [ -z "$2" ]; then
                    err "--version requires a value (e.g. v0.2.0)"
                    exit 2
                fi
                OBELO_VERSION=$2
                shift 2
                ;;
            --version=*)
                OBELO_VERSION=${1#--version=}
                if [ -z "$OBELO_VERSION" ]; then
                    err "--version requires a non-empty value"
                    exit 2
                fi
                shift
                ;;
            --install-dir)
                if [ $# -lt 2 ] || [ -z "$2" ]; then
                    err "--install-dir requires a path"
                    exit 2
                fi
                INSTALL_DIR=$2
                shift 2
                ;;
            --install-dir=*)
                INSTALL_DIR=${1#--install-dir=}
                if [ -z "$INSTALL_DIR" ]; then
                    err "--install-dir requires a non-empty path"
                    exit 2
                fi
                shift
                ;;
            --no-service)
                OBELO_NO_SERVICE=1
                shift
                ;;
            --uninstall)
                ACTION="uninstall"
                shift
                ;;
            -h|--help)
                usage
                exit 0
                ;;
            *)
                err "Unknown option: $1"
                printf 'Run with --help for usage.\n' >&2
                exit 2
                ;;
        esac
    done

    INSTALL_DIR=$(strip_trailing_slash "$INSTALL_DIR")
    if [ -n "$OBELO_SYSROOT" ]; then
        OBELO_SYSROOT=$(strip_trailing_slash "$OBELO_SYSROOT")
        if [ "$OBELO_SYSROOT" = "/" ]; then
            OBELO_SYSROOT=""
        fi
    fi
    if [ -n "$OBELO_DOWNLOAD_BASE_URL" ]; then
        OBELO_DOWNLOAD_BASE_URL=$(strip_trailing_slash "$OBELO_DOWNLOAD_BASE_URL")
    fi
}

detect_os() {
    _os=$(uname -s 2>/dev/null || printf 'unknown')
    case "$_os" in
        Linux)
            ;;
        Darwin)
            err "This installer is for Linux only (detected macOS)."
            printf 'On macOS, install Obelo via Homebrew or download the .dmg from:\n' >&2
            printf '  https://github.com/%s/releases/latest\n' "$OBELO_REPO" >&2
            exit 1
            ;;
        MINGW*|MSYS*|CYGWIN*|Windows_NT)
            err "This installer is for Linux only (detected Windows)."
            printf 'On Windows, download the installer from:\n' >&2
            printf '  https://github.com/%s/releases/latest\n' "$OBELO_REPO" >&2
            exit 1
            ;;
        *)
            err "Unsupported operating system: ${_os}. This installer supports Linux only."
            exit 1
            ;;
    esac
}

detect_arch() {
    _machine=$(uname -m 2>/dev/null || printf 'unknown')
    case "$_machine" in
        x86_64|amd64)
            ARCH="amd64"
            ;;
        aarch64|arm64)
            ARCH="arm64"
            ;;
        *)
            err "Unsupported Linux architecture: ${_machine} (supported: x86_64/amd64, aarch64/arm64)."
            exit 1
            ;;
    esac
}

detect_downloader() {
    if command -v curl >/dev/null 2>&1; then
        DOWNLOADER="curl"
    elif command -v wget >/dev/null 2>&1; then
        DOWNLOADER="wget"
    else
        err "Neither curl nor wget is installed. Install one of them and re-run."
        exit 1
    fi
}

download_file() {
    _dl_url=$1
    _dl_dest=$2

    case "$_dl_url" in
        file://*)
            _dl_path=${_dl_url#file://}
            if [ ! -f "$_dl_path" ]; then
                err "File not found: ${_dl_path}"
                return 1
            fi
            if [ "$DOWNLOADER" = "curl" ]; then
                curl -fsSL -o "$_dl_dest" "$_dl_url"
            else
                cp -f "$_dl_path" "$_dl_dest"
            fi
            return 0
            ;;
    esac

    if [ "$DOWNLOADER" = "curl" ]; then
        curl -fsSL -o "$_dl_dest" "$_dl_url"
    else
        wget -q -O "$_dl_dest" "$_dl_url"
    fi
}

resolve_latest_tag() {
    _latest_url="https://github.com/${OBELO_REPO}/releases/latest"
    _api_url="https://api.github.com/repos/${OBELO_REPO}/releases/latest"
    _resolved_tag=""

    if [ "$DOWNLOADER" = "curl" ]; then
        _effective=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$_latest_url" 2>/dev/null || true)
        case "$_effective" in
            */releases/tag/*)
                _resolved_tag=${_effective##*/releases/tag/}
                _resolved_tag=${_resolved_tag%%\?*}
                _resolved_tag=${_resolved_tag%%#*}
                ;;
        esac
        if [ -z "$_resolved_tag" ]; then
            _json=$(curl -fsSL -H "Accept: application/vnd.github+json" "$_api_url" 2>/dev/null || true)
            _resolved_tag=$(printf '%s\n' "$_json" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
        fi
    else
        _headers=$(wget -S -O /dev/null "$_latest_url" 2>&1 || true)
        _loc=$(printf '%s\n' "$_headers" | sed -n 's/^[[:space:]]*[Ll][Oo][Cc][Aa][Tt][Ii][Oo][Nn]:[[:space:]]*//p' | tr -d '\r' | grep '/releases/tag/' | tail -n 1 || true)
        case "$_loc" in
            */releases/tag/*)
                _resolved_tag=${_loc##*/releases/tag/}
                _resolved_tag=${_resolved_tag%%\?*}
                _resolved_tag=${_resolved_tag%%#*}
                ;;
        esac
        if [ -z "$_resolved_tag" ]; then
            _json=$(wget -q -O - "$_api_url" 2>/dev/null || true)
            _resolved_tag=$(printf '%s\n' "$_json" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
        fi
    fi

    if [ -z "$_resolved_tag" ]; then
        err "Could not determine the latest release for ${OBELO_REPO}."
        printf 'Check your network connection or specify a version explicitly with --version vX.Y.Z.\n' >&2
        exit 1
    fi

    printf '%s' "$_resolved_tag"
}

resolve_version() {
    if [ -z "$OBELO_VERSION" ]; then
        if [ -n "$OBELO_DOWNLOAD_BASE_URL" ]; then
            err "OBELO_DOWNLOAD_BASE_URL is set without a version; pass --version vX.Y.Z or set OBELO_VERSION."
            exit 2
        fi
        info "Resolving latest release for ${OBELO_REPO}..."
        OBELO_VERSION=$(resolve_latest_tag)
    fi

    VERSION=${OBELO_VERSION#v}
    if [ -z "$VERSION" ]; then
        err "Invalid version: '${OBELO_VERSION}'"
        exit 2
    fi
    case "$VERSION" in
        */*|*..*|*[[:space:]]*)
            err "Invalid version string: '${OBELO_VERSION}'"
            exit 2
            ;;
    esac
    TAG="v${VERSION}"
    ARCHIVE_NAME="obelo_${VERSION}_linux_${ARCH}.tar.gz"
}

compute_sha256() {
    _hash_file=$1
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$_hash_file" | awk '{ print tolower($1) }'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$_hash_file" | awk '{ print tolower($1) }'
    else
        err "Neither sha256sum nor shasum is installed; cannot verify download integrity."
        exit 1
    fi
}

verify_checksum() {
    _archive_path=$1
    _sums_path=$2

    _expected=$(tr -d '\r' < "$_sums_path" | awk -v target="$ARCHIVE_NAME" '
        {
            hash = $1
            file = $2
            sub(/^\*/, "", file)
            sub(/^\.\//, "", file)
            if (file == target) {
                print tolower(hash)
                exit
            }
        }
    ')

    if [ -z "$_expected" ]; then
        err "Checksum entry for ${ARCHIVE_NAME} not found in SHA256SUMS."
        exit 1
    fi

    if ! printf '%s' "$_expected" | grep -Eq '^[0-9a-f]{64}$'; then
        err "Malformed SHA256 checksum for ${ARCHIVE_NAME} in SHA256SUMS: '${_expected}'"
        exit 1
    fi

    _actual=$(compute_sha256 "$_archive_path")
    if [ "$_actual" != "$_expected" ]; then
        err "SHA256 checksum verification FAILED for ${ARCHIVE_NAME}!"
        printf '  Expected: %s\n' "$_expected" >&2
        printf '  Actual:   %s\n' "$_actual" >&2
        exit 1
    fi

    info "SHA256 checksum verified (${ARCHIVE_NAME})."
}

has_systemd() {
    command -v systemctl >/dev/null 2>&1 && [ -d "${OBELO_SYSROOT}/run/systemd/system" ]
}

has_openrc() {
    command -v rc-service >/dev/null 2>&1 && [ -d "${OBELO_SYSROOT}/etc/init.d" ]
}

is_root() {
    [ "$(id -u)" -eq 0 ]
}

stop_running_service_for_upgrade() {
    if ! is_root || is_truthy "$OBELO_NO_SERVICE"; then
        return 0
    fi

    if has_systemd; then
        if systemctl is-active --quiet obelo.service >/dev/null 2>&1; then
            info "Stopping running obelo.service for upgrade..."
            systemctl stop obelo.service
            WAS_RUNNING_SYSTEMD=1
        fi
    elif has_openrc; then
        if [ -e "${OBELO_SYSROOT}/run/openrc/softlevel" ] && [ -x "${OBELO_SYSROOT}/etc/init.d/obelo" ]; then
            if rc-service obelo status >/dev/null 2>&1; then
                info "Stopping running OpenRC obelo service for upgrade..."
                rc-service obelo stop
                WAS_RUNNING_OPENRC=1
            fi
        fi
    fi
}

install_binary() {
    _src_bin=$1

    if ! mkdir -p "$INSTALL_DIR" 2>/dev/null; then
        err "Cannot create install directory ${INSTALL_DIR}. Try running with sudo or pass --install-dir."
        exit 1
    fi
    if [ ! -w "$INSTALL_DIR" ]; then
        err "Install directory ${INSTALL_DIR} is not writable. Try running with sudo or pass --install-dir."
        exit 1
    fi

    stop_running_service_for_upgrade

    TMP_BIN="${INSTALL_DIR}/.obelo.tmp.$$"
    cp -f "$_src_bin" "$TMP_BIN"
    chmod 755 "$TMP_BIN"
    mv -f "$TMP_BIN" "${INSTALL_DIR}/obelo"
    TMP_BIN=""

    info "Installed obelo ${TAG} to ${INSTALL_DIR}/obelo"
}

group_exists() {
    _grp=$1
    if command -v getent >/dev/null 2>&1 && [ -z "$OBELO_SYSROOT" ]; then
        getent group "$_grp" >/dev/null 2>&1
        return $?
    fi
    [ -r "${OBELO_SYSROOT}/etc/group" ] && grep -q "^${_grp}:" "${OBELO_SYSROOT}/etc/group"
}

user_exists() {
    _usr=$1
    if [ -z "$OBELO_SYSROOT" ]; then
        id "$_usr" >/dev/null 2>&1
        return $?
    fi
    [ -r "${OBELO_SYSROOT}/etc/passwd" ] && grep -q "^${_usr}:" "${OBELO_SYSROOT}/etc/passwd"
}

ensure_obelo_user() {
    if ! group_exists obelo; then
        info "Creating system group 'obelo'..."
        if command -v groupadd >/dev/null 2>&1; then
            groupadd --system obelo
        elif command -v addgroup >/dev/null 2>&1; then
            addgroup -S obelo
        else
            err "Neither groupadd nor addgroup is available to create system group 'obelo'."
            exit 1
        fi
    fi

    if ! user_exists obelo; then
        info "Creating system user 'obelo'..."
        _nologin="/bin/false"
        if [ -x /usr/sbin/nologin ]; then
            _nologin="/usr/sbin/nologin"
        elif [ -x /sbin/nologin ]; then
            _nologin="/sbin/nologin"
        fi

        if command -v useradd >/dev/null 2>&1; then
            useradd --system --gid obelo --home-dir /var/lib/obelo --no-create-home --shell "$_nologin" obelo
        elif command -v adduser >/dev/null 2>&1; then
            adduser -S -D -H -h /var/lib/obelo -s "$_nologin" -G obelo obelo
        else
            err "Neither useradd nor adduser is available to create system user 'obelo'."
            exit 1
        fi
    fi

    for _hw_grp in render video; do
        if group_exists "$_hw_grp"; then
            if command -v usermod >/dev/null 2>&1; then
                usermod -aG "$_hw_grp" obelo >/dev/null 2>&1 || true
            elif command -v addgroup >/dev/null 2>&1; then
                addgroup obelo "$_hw_grp" >/dev/null 2>&1 || true
            fi
        fi
    done
}

ensure_data_and_config() {
    _data_dir="${OBELO_SYSROOT}/var/lib/obelo"
    _etc_dir="${OBELO_SYSROOT}/etc/obelo"
    _env_file="${_etc_dir}/obelo.env"

    mkdir -p "$_data_dir"
    chown obelo:obelo "$_data_dir"
    chmod 750 "$_data_dir"

    mkdir -p "$_etc_dir"
    chmod 755 "$_etc_dir"

    if [ ! -e "$_env_file" ]; then
        cat > "$_env_file" <<'EOF'
# Obelo Media Server configuration
# Uncomment and edit values below, then restart the obelo service.
#
# HTTP listen address (default: :8080)
# OBELO_LISTEN_ADDR=:8080
#
# Display name published on the local network (default: hostname)
# OBELO_SERVER_NAME=Obelo
#
# Hardware transcoding backend: auto, off, vaapi, qsv, nvenc (default: auto)
# OBELO_HARDWARE_ACCEL=auto
#
# Library scan interval (Go duration, e.g. 30m; 0 disables scheduled scans)
# OBELO_SCAN_INTERVAL=30m
#
# Native TLS mode: off, files, acme (default: off)
# OBELO_TLS_MODE=off
# OBELO_TLS_LISTEN_ADDR=:8443
# OBELO_TLS_CERT=/path/to/fullchain.pem
# OBELO_TLS_KEY=/path/to/privkey.pem
# OBELO_TLS_DOMAINS=media.example.com
#
# Metadata provider keys (optional; can also be configured in the web UI)
# OBELO_TMDB_API_KEY=
# OBELO_FANART_TV_API_KEY=
# OBELO_OPENSUBTITLES_API_KEY=
EOF
        chown root:obelo "$_env_file"
        chmod 640 "$_env_file"
        info "Created starter configuration at /etc/obelo/obelo.env"
    else
        info "Preserving existing configuration at /etc/obelo/obelo.env"
    fi
}

setup_systemd_service() {
    _unit_dir="${OBELO_SYSROOT}/etc/systemd/system"
    _unit_file="${_unit_dir}/obelo.service"

    ensure_obelo_user
    ensure_data_and_config

    mkdir -p "$_unit_dir"
    cat > "$_unit_file" <<EOF
[Unit]
Description=Obelo Media Server
Documentation=https://github.com/${OBELO_REPO}
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=obelo
Group=obelo
WorkingDirectory=/var/lib/obelo
Environment=OBELO_DATA_DIR=/var/lib/obelo
Environment=OBELO_ENV_FILE=/etc/obelo/obelo.env
EnvironmentFile=-/etc/obelo/obelo.env
ExecStart=${INSTALL_DIR}/obelo
Restart=on-failure
RestartSec=5
TimeoutStopSec=15

[Install]
WantedBy=multi-user.target
EOF
    chmod 644 "$_unit_file"

    info "Configuring systemd service (obelo.service)..."
    systemctl daemon-reload
    systemctl enable obelo.service >/dev/null 2>&1 || systemctl enable obelo.service

    if [ "$WAS_RUNNING_SYSTEMD" -eq 1 ]; then
        systemctl start obelo.service
        info "Restarted obelo.service."
    else
        systemctl restart obelo.service
        info "Started obelo.service."
    fi

    printf '\n'
    info "Obelo is installed and running as a systemd service."
    printf '  Service status:  systemctl status obelo\n'
    printf '  Service logs:    journalctl -u obelo -f\n'
    printf '  Configuration:   /etc/obelo/obelo.env\n'
    printf '  Data directory:  /var/lib/obelo\n'
}

setup_openrc_service() {
    _init_file="${OBELO_SYSROOT}/etc/init.d/obelo"
    _log_file="${OBELO_SYSROOT}/var/log/obelo.log"

    ensure_obelo_user
    ensure_data_and_config

    mkdir -p "${OBELO_SYSROOT}/var/log"
    if [ ! -e "$_log_file" ]; then
        : > "$_log_file"
    fi
    chown obelo:obelo "$_log_file"
    chmod 640 "$_log_file"

    cat > "$_init_file" <<EOF
#!/sbin/openrc-run

name="obelo"
description="Obelo Media Server"

command="${INSTALL_DIR}/obelo"
command_user="obelo:obelo"
directory="/var/lib/obelo"
supervisor="supervise-daemon"
pidfile="/run/\${RC_SVCNAME}.pid"
output_log="/var/log/obelo.log"
error_log="/var/log/obelo.log"

depend() {
    need net
    after firewall
}

start_pre() {
    checkpath --directory --owner obelo:obelo --mode 0750 /var/lib/obelo
    checkpath --file --owner obelo:obelo --mode 0640 /var/log/obelo.log
    : "\${OBELO_DATA_DIR:=/var/lib/obelo}"
    : "\${OBELO_ENV_FILE:=/etc/obelo/obelo.env}"
    export OBELO_DATA_DIR OBELO_ENV_FILE
}
EOF
    chmod 755 "$_init_file"

    if command -v rc-update >/dev/null 2>&1; then
        rc-update add obelo default >/dev/null 2>&1 || rc-update add obelo default
    fi

    if [ -e "${OBELO_SYSROOT}/run/openrc/softlevel" ]; then
        if [ "$WAS_RUNNING_OPENRC" -eq 1 ]; then
            rc-service obelo start
            info "Restarted OpenRC obelo service."
        else
            rc-service obelo restart || rc-service obelo start
            info "Started OpenRC obelo service."
        fi
    else
        info "OpenRC is not actively running (e.g. inside a container); installed and enabled /etc/init.d/obelo without starting it."
    fi

    printf '\n'
    info "Obelo is installed with OpenRC service integration."
    printf '  Service control: rc-service obelo status|start|stop|restart\n'
    printf '  Service logs:    /var/log/obelo.log\n'
    printf '  Configuration:   /etc/obelo/obelo.env\n'
    printf '  Data directory:  /var/lib/obelo\n'
}

print_manual_instructions() {
    printf '\n'
    info "Binary installed without system service integration."
    printf 'Run Obelo manually with:\n'
    # shellcheck disable=SC2016
    printf '  OBELO_DATA_DIR="$HOME/.local/share/obelo" %s/obelo\n' "$INSTALL_DIR"
    if ! is_root && ! is_truthy "$OBELO_NO_SERVICE"; then
        printf '\nTo install and enable the systemd/OpenRC service automatically, re-run as root (e.g. with sudo).\n'
    fi
}

setup_service() {
    if is_truthy "$OBELO_NO_SERVICE"; then
        print_manual_instructions
        return 0
    fi

    if ! is_root; then
        print_manual_instructions
        return 0
    fi

    if has_systemd; then
        setup_systemd_service
    elif has_openrc; then
        setup_openrc_service
    else
        info "No supported init system detected (systemd or OpenRC)."
        print_manual_instructions
    fi
}

check_ffmpeg() {
    _missing=""
    if ! command -v ffmpeg >/dev/null 2>&1; then
        _missing="ffmpeg"
    fi
    if ! command -v ffprobe >/dev/null 2>&1; then
        if [ -n "$_missing" ]; then
            _missing="${_missing} and ffprobe"
        else
            _missing="ffprobe"
        fi
    fi

    if [ -n "$_missing" ]; then
        printf '\n' >&2
        printf '========================================================================\n' >&2
        warn "${_missing} not found on PATH."
        printf 'Obelo requires ffmpeg and ffprobe for media probing and transcoding.\n' >&2
        printf 'Install FFmpeg using your distribution package manager:\n' >&2
        printf '  Debian / Ubuntu:  sudo apt update && sudo apt install -y ffmpeg\n' >&2
        printf '  Fedora / RHEL:    sudo dnf install -y ffmpeg-free\n' >&2
        printf '  Arch Linux:       sudo pacman -S ffmpeg\n' >&2
        printf '  Alpine Linux:     sudo apk add ffmpeg\n' >&2
        printf '========================================================================\n' >&2
    fi
}

do_install() {
    detect_os
    detect_arch
    detect_downloader

    if ! command -v tar >/dev/null 2>&1; then
        err "tar is required to extract the release archive."
        exit 1
    fi

    resolve_version

    if [ -n "$OBELO_DOWNLOAD_BASE_URL" ]; then
        _base_url="$OBELO_DOWNLOAD_BASE_URL"
    else
        _base_url="https://github.com/${OBELO_REPO}/releases/download/${TAG}"
    fi

    TMP_DIR=$(mktemp -d)
    _archive_path="${TMP_DIR}/${ARCHIVE_NAME}"
    _sums_path="${TMP_DIR}/SHA256SUMS"

    info "Downloading Obelo ${TAG} for linux/${ARCH}..."
    download_file "${_base_url}/${ARCHIVE_NAME}" "$_archive_path"
    download_file "${_base_url}/SHA256SUMS" "$_sums_path"

    verify_checksum "$_archive_path" "$_sums_path"

    info "Extracting ${ARCHIVE_NAME}..."
    tar -xzf "$_archive_path" -C "$TMP_DIR"

    _extracted_bin="${TMP_DIR}/obelo_${VERSION}_linux_${ARCH}/obelo"
    if [ ! -f "$_extracted_bin" ]; then
        err "Expected binary not found in archive: obelo_${VERSION}_linux_${ARCH}/obelo"
        exit 1
    fi

    install_binary "$_extracted_bin"
    setup_service
    check_ffmpeg
}

do_uninstall() {
    detect_os

    _unit_file="${OBELO_SYSROOT}/etc/systemd/system/obelo.service"
    _init_file="${OBELO_SYSROOT}/etc/init.d/obelo"
    _bin_file="${INSTALL_DIR}/obelo"

    if [ -e "$_unit_file" ]; then
        if ! is_root; then
            err "Root privileges are required to remove ${_unit_file}. Re-run with sudo."
            exit 1
        fi
        if has_systemd; then
            info "Stopping and disabling systemd obelo.service..."
            systemctl stop obelo.service >/dev/null 2>&1 || true
            systemctl disable obelo.service >/dev/null 2>&1 || true
        fi
        rm -f "$_unit_file"
        if has_systemd; then
            systemctl daemon-reload >/dev/null 2>&1 || true
        fi
        info "Removed /etc/systemd/system/obelo.service"
    fi

    if [ -e "$_init_file" ]; then
        if ! is_root; then
            err "Root privileges are required to remove ${_init_file}. Re-run with sudo."
            exit 1
        fi
        if command -v rc-service >/dev/null 2>&1 && [ -e "${OBELO_SYSROOT}/run/openrc/softlevel" ]; then
            info "Stopping OpenRC obelo service..."
            rc-service obelo stop >/dev/null 2>&1 || true
        fi
        if command -v rc-update >/dev/null 2>&1; then
            rc-update del obelo default >/dev/null 2>&1 || true
        fi
        rm -f "$_init_file"
        info "Removed /etc/init.d/obelo"
    fi

    if [ -e "$_bin_file" ] || [ -L "$_bin_file" ]; then
        if [ ! -w "$INSTALL_DIR" ]; then
            err "Cannot remove ${_bin_file} (directory not writable). Re-run with sudo or pass --install-dir."
            exit 1
        fi
        rm -f "$_bin_file"
        info "Removed ${_bin_file}"
    else
        info "Binary not found at ${_bin_file} (already removed)."
    fi

    printf '\n'
    info "Obelo has been uninstalled."
    printf 'Your data and configuration were preserved:\n'
    printf '  Data directory:  /var/lib/obelo\n'
    printf '  Configuration:   /etc/obelo\n'
    printf 'Remove them manually if you no longer need them.\n'
}

main() {
    parse_args "$@"
    case "$ACTION" in
        install)
            do_install
            ;;
        uninstall)
            do_uninstall
            ;;
    esac
}

main "$@"
