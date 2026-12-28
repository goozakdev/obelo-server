#!/bin/sh
# Package postinstall script for obelo (.deb and .rpm).
# Ensures runtime directories/permissions and manages the obelo systemd unit.
set -eu

if [ ! -d /var/lib/obelo ]; then
  mkdir -p /var/lib/obelo
fi
chown obelo:obelo /var/lib/obelo
chmod 0750 /var/lib/obelo

if [ -d /etc/obelo ]; then
  chgrp obelo /etc/obelo
  chmod 0750 /etc/obelo
fi

if [ -f /etc/obelo/obelo.env ]; then
  chgrp obelo /etc/obelo/obelo.env
  chmod 0640 /etc/obelo/obelo.env
fi

# Distinguish fresh install from upgrade across dpkg and rpm:
#   Debian/Ubuntu: postinst configure           (fresh install)
#                  postinst configure <old-ver> (upgrade)
#   Fedora/RHEL:   %post 1                      (fresh install)
#                  %post 2+                     (upgrade)
is_install=0
is_upgrade=0
case "${1:-}" in
  configure)
    if [ -n "${2:-}" ]; then
      is_upgrade=1
    else
      is_install=1
    fi
    ;;
  1)
    is_install=1
    ;;
  ''|*[!0-9]*)
    ;;
  *)
    if [ "$1" -ge 2 ]; then
      is_upgrade=1
    fi
    ;;
esac

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl daemon-reload || true
  if [ "$is_install" -eq 1 ]; then
    systemctl enable obelo.service || true
    systemctl start obelo.service || true
  elif [ "$is_upgrade" -eq 1 ]; then
    systemctl try-restart obelo.service || true
  fi
fi
