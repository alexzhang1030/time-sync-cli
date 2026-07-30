#!/usr/bin/env bash
set -euo pipefail

BINARY="${1:-./timesync}"
RUNTIME_DIR="$(mktemp -d "${TMPDIR:-/tmp}/timesync-api-smoke.XXXXXX")"
SOCKET_PATH="${RUNTIME_DIR}/api.sock"
STDOUT_LOG="${RUNTIME_DIR}/stdout.log"
STDERR_LOG="${RUNTIME_DIR}/stderr.log"
API_PID=""

cleanup() {
  if [[ -n "${API_PID}" ]] && kill -0 "${API_PID}" >/dev/null 2>&1; then
    kill "${API_PID}" >/dev/null 2>&1 || true
    wait "${API_PID}" >/dev/null 2>&1 || true
  fi
  rm -rf "${RUNTIME_DIR}"
}
trap cleanup EXIT

"${BINARY}" api \
  --unix-socket "${SOCKET_PATH}" \
  --unix-socket-mode 0600 \
  --interval 100ms \
  --stable-for 0 \
  >"${STDOUT_LOG}" 2>"${STDERR_LOG}" &
API_PID="$!"

for _ in {1..100}; do
  if [[ -S "${SOCKET_PATH}" ]]; then
    break
  fi
  if ! kill -0 "${API_PID}" >/dev/null 2>&1; then
    cat "${STDOUT_LOG}" >&2
    cat "${STDERR_LOG}" >&2
    exit 1
  fi
  sleep 0.05
done

test -S "${SOCKET_PATH}"
curl --fail --silent --show-error --unix-socket "${SOCKET_PATH}" \
  http://localhost/v1/status >"${RUNTIME_DIR}/status.json"

READINESS_CODE="$(curl --silent --show-error --output "${RUNTIME_DIR}/readiness.json" \
  --write-out '%{http_code}' --unix-socket "${SOCKET_PATH}" \
  http://localhost/v1/readiness)"
case "${READINESS_CODE}" in
  200 | 503) ;;
  *)
    cat "${RUNTIME_DIR}/readiness.json" >&2
    exit 1
    ;;
esac

curl --fail --silent --show-error --unix-socket "${SOCKET_PATH}" \
  http://localhost/metrics >"${RUNTIME_DIR}/metrics.txt"
grep -q '^timesync_ready ' "${RUNTIME_DIR}/metrics.txt"
grep -q '^timesync_status_collection_errors_total ' "${RUNTIME_DIR}/metrics.txt"

EVENT_STATUS=0
curl --silent --no-buffer --max-time 2 --unix-socket "${SOCKET_PATH}" \
  http://localhost/v1/events >"${RUNTIME_DIR}/events.txt" \
  2>"${RUNTIME_DIR}/events.stderr" || EVENT_STATUS="$?"
case "${EVENT_STATUS}" in
  0 | 28) ;;
  *)
    cat "${RUNTIME_DIR}/events.stderr" >&2
    exit "${EVENT_STATUS}"
    ;;
esac
grep -q '^event: snapshot$' "${RUNTIME_DIR}/events.txt"
grep -q '"schema_version":"1.1"' "${RUNTIME_DIR}/events.txt"

echo "API smoke test passed"
