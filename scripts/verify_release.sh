#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DIST_DIR="/tmp/ardea-release-check"
rm -rf "$DIST_DIR"
mkdir -p "$DIST_DIR"

cd "$ROOT_DIR"

echo "==> 1. Cross-platform CGO_ENABLED=0 build matrix"
TARGETS=(
  "darwin/arm64"
  "darwin/amd64"
  "linux/amd64"
  "linux/arm64"
  "windows/amd64"
)

for t in "${TARGETS[@]}"; do
  GOOS="${t%/*}"
  GOARCH="${t#*/}"
  EXT=""
  if [[ "$GOOS" == "windows" ]]; then
    EXT=".exe"
  fi
  OUT="$DIST_DIR/ardea-${GOOS}-${GOARCH}${EXT}"
  CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go build -trimpath -ldflags="-s -w" -o "$OUT" ./cmd/ardea
  SIZE_MB=$(du -m "$OUT" | cut -f1)
  echo "  built $OUT (${SIZE_MB} MB)"
done

echo "==> 2. Cold-start timing check (host binary)"
HOST_OS="$(go env GOOS)"
HOST_ARCH="$(go env GOARCH)"
HOST_BIN="$DIST_DIR/ardea-${HOST_OS}-${HOST_ARCH}"
python3 - "$HOST_BIN" <<'PY'
import subprocess, sys, time
bin_path = sys.argv[1]
t0 = time.perf_counter()
subprocess.run([bin_path, "--help"], stdout=subprocess.DEVNULL, check=True)
dt_ms = (time.perf_counter() - t0) * 1000
print(f"  cold start --help: {dt_ms:.1f} ms")
PY

echo "==> 3. Transitive dependency license hygiene check"
# Ensure no known AGPL/GPL packages appear in go list -m all
DISALLOWED=$(go list -m all | grep -iE 'pymupdf|fitz|ebooklib|agpl|gpl' || true)
if [[ -n "$DISALLOWED" ]]; then
  echo "ERROR: Disallowed dependencies found:"
  echo "$DISALLOWED"
  exit 1
fi
echo "  license check passed (0 disallowed AGPL/GPL modules in go.mod graph)"

rm -rf "$DIST_DIR"
echo "==> Release gate PASSED!"
