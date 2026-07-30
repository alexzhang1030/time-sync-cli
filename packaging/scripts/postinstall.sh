#!/bin/sh
set -eu

if command -v systemd-sysusers >/dev/null 2>&1; then
  systemd-sysusers /usr/lib/sysusers.d/time-sync-cli.conf
fi

if command -v systemctl >/dev/null 2>&1; then
  systemctl daemon-reload >/dev/null 2>&1 || :
  systemctl try-restart timesync-api.service >/dev/null 2>&1 || :
fi
