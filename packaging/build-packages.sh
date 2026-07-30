#!/usr/bin/env bash
# Build .deb and .rpm packages from a compiled timesync binary.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

VERSION="${1:?usage: build-packages.sh <version> <arch> <binary> [outdir]}"
ARCH="${2:?usage: build-packages.sh <version> <arch> <binary> [outdir]}"
BINARY="${3:?usage: build-packages.sh <version> <arch> <binary> [outdir]}"
OUTDIR="${4:-dist/packages}"

case "$ARCH" in
  amd64 | arm64) ;;
  *)
    echo "unsupported arch: $ARCH (expected amd64 or arm64)" >&2
    exit 1
    ;;
esac

if [[ "$BINARY" != /* ]]; then
  BINARY="${ROOT}/${BINARY#./}"
fi
if [[ ! -f "$BINARY" ]]; then
  echo "binary not found: $BINARY" >&2
  exit 1
fi
BINARY="$(cd "$(dirname "$BINARY")" && pwd)/$(basename "$BINARY")"

VERSION="${VERSION#v}"
mkdir -p "$OUTDIR"

NFPM_CONFIG="$(mktemp "${TMPDIR:-/tmp}/timesync-nfpm.XXXXXX")"
trap 'rm -f "$NFPM_CONFIG"' EXIT

export VERSION ARCH BINARY
envsubst '${VERSION} ${ARCH} ${BINARY}' < packaging/nfpm.yaml.tpl > "$NFPM_CONFIG"

nfpm pkg -f "$NFPM_CONFIG" --packager deb --target "$OUTDIR"
nfpm pkg -f "$NFPM_CONFIG" --packager rpm --target "$OUTDIR"

ls -1 "$OUTDIR"
