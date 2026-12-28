#!/bin/sh
# Package preinstall script for obelo (.deb and .rpm).
# Idempotently ensures the obelo system user/group exist and adds obelo to the
# host's render and video groups when present so VAAPI/QSV hardware transcoding
# works out of the box.
set -eu

if ! getent group obelo >/dev/null 2>&1; then
  groupadd -r obelo
fi

nologin=/sbin/nologin
if [ -x /usr/sbin/nologin ]; then
  nologin=/usr/sbin/nologin
elif [ -x /sbin/nologin ]; then
  nologin=/sbin/nologin
else
  nologin=/bin/false
fi

if ! getent passwd obelo >/dev/null 2>&1; then
  useradd -r -g obelo -d /var/lib/obelo -M -s "$nologin" -c "Obelo Media Server" obelo
fi

for grp in render video; do
  if getent group "$grp" >/dev/null 2>&1; then
    usermod -aG "$grp" obelo >/dev/null 2>&1 || true
  fi
done
