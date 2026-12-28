#!/bin/sh
# Package preremove script for obelo (.deb and .rpm).
# Stops and disables the systemd service on full uninstall only (never on upgrade).
set -eu

# Distinguish full uninstall from upgrade across dpkg and rpm:
#   Debian/Ubuntu: prerm remove  (uninstall) vs prerm upgrade <new-ver>
#   Fedora/RHEL:   %preun 0      (uninstall) vs %preun 1+ (upgrade)
is_uninstall=0
case "${1:-}" in
  remove|0)
    is_uninstall=1
    ;;
esac

if [ "$is_uninstall" -eq 1 ]; then
  if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    systemctl stop obelo.service || true
    systemctl disable obelo.service || true
  fi
fi
