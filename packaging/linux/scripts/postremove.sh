#!/bin/sh
# Package postremove script for obelo (.deb and .rpm).
# Reloads systemd units while preserving user data (/var/lib/obelo) and
# configuration (/etc/obelo).
set -eu

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl daemon-reload || true
fi

# /var/lib/obelo (SQLite database, artwork and subtitle caches) and /etc/obelo
# (configuration) are intentionally preserved across package removal so user
# library state is never lost on uninstall or reinstall.
