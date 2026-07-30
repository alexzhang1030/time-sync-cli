#!/bin/sh
set -eu

case "${1:-}" in
  remove | purge | 0)
    if command -v systemctl >/dev/null 2>&1; then
      systemctl disable --now timesync-api.service >/dev/null 2>&1 || :
    fi
    ;;
esac
