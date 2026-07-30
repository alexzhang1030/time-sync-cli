#!/usr/bin/env bash
set -euo pipefail

SOCKET_PATH="${1:-/run/timesync/api.sock}"

sudo timesync status
systemctl is-enabled timesync-api.service
systemctl is-active timesync-api.service
test -S "${SOCKET_PATH}"

curl --fail --silent --show-error --unix-socket "${SOCKET_PATH}" \
  http://localhost/v1/status >/dev/null

READINESS_CODE="$(curl --silent --show-error --output /dev/null \
  --write-out '%{http_code}' --unix-socket "${SOCKET_PATH}" \
  http://localhost/v1/readiness)"
case "${READINESS_CODE}" in
  200 | 503) ;;
  *) exit 1 ;;
esac

curl --fail --silent --show-error --unix-socket "${SOCKET_PATH}" \
  http://localhost/metrics | grep -q '^timesync_ready '

if systemctl is-enabled --quiet timesync-ptp-guard.timer; then
  sudo timesync guard-ptp
  systemctl is-enabled timesync-ptp-guard.timer
  systemctl is-active timesync-ptp-guard.timer
fi

echo "Host API acceptance passed"
