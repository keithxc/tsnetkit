#!/usr/bin/env bash
# Build TSNetKit native desktop library:
#   linux  -> libtsnetkit.a (static) or libtsnetkit.so (shared)
#   darwin -> libtsnetkit.a (static) or libtsnetkit.dylib (shared)
#   windows -> tsnetkit.dll + tsnetkit.def (+ tsnetkit.lib when dlltool is available)
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
KIT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
GO_DIR="$KIT_ROOT/go"
HEADER_DIR="$KIT_ROOT/include"
source "$SCRIPT_DIR/ts-tags.sh"

TARGET_OS="${TSNETKIT_TARGET_OS:-$(uname -s | tr '[:upper:]' '[:lower:]')}"
TARGET_ARCH="${TSNETKIT_TARGET_ARCH:-$(uname -m)}"
case "$TARGET_ARCH" in
  x86_64|amd64) GOARCH="amd64" ;;
  arm64|aarch64) GOARCH="arm64" ;;
  *) echo "Unsupported arch: $TARGET_ARCH" >&2; exit 1 ;;
esac

BUILD_MODE="${TSNETKIT_BUILD_MODE:-}"
if [[ -z "$BUILD_MODE" ]]; then
  if [[ "$TARGET_OS" == "windows" ]]; then
    BUILD_MODE="c-shared"
  else
    BUILD_MODE="c-archive"
  fi
fi

BUILD_ROOT="${TSNETKIT_BUILD_ROOT:-${TMPDIR:-/tmp}/tsnetkit-desktop-build}"
OUT_DIR="${TSNETKIT_OUT_DIR:-$BUILD_ROOT/$TARGET_OS-$GOARCH}"
GOMODCACHE="${GOMODCACHE:-$BUILD_ROOT/go-mod-cache}"
GOCACHE="${GOCACHE:-$BUILD_ROOT/go-build-cache}"
export GOMODCACHE GOCACHE

GO_BIN="$(command -v go || true)"
if [[ -z "$GO_BIN" ]]; then
  exec nix shell nixpkgs#go -c bash "$0" "$@"
fi

mkdir -p "$OUT_DIR/lib" "$OUT_DIR/include" "$GOMODCACHE" "$GOCACHE"
cp "$HEADER_DIR/tsnetkit_api.h" "$OUT_DIR/include/tsnetkit_api.h"

CC_BIN="${CC:-}"
if [[ -z "$CC_BIN" ]]; then
  case "$TARGET_OS-$GOARCH" in
    darwin-*) CC_BIN="/usr/bin/clang" ;;
    windows-amd64) CC_BIN="x86_64-w64-mingw32-gcc" ;;
    windows-arm64) CC_BIN="aarch64-w64-mingw32-clang" ;;
    linux-*) CC_BIN="cc" ;;
  esac
fi

OUT_FILE=""
case "$TARGET_OS-$BUILD_MODE" in
  windows-c-shared) OUT_FILE="$OUT_DIR/lib/tsnetkit.dll" ;;
  darwin-c-shared)  OUT_FILE="$OUT_DIR/lib/libtsnetkit.dylib" ;;
  linux-c-shared)   OUT_FILE="$OUT_DIR/lib/libtsnetkit.so" ;;
  *-c-archive)      OUT_FILE="$OUT_DIR/lib/libtsnetkit.a" ;;
  *) echo "Unsupported mode: $TARGET_OS / $BUILD_MODE" >&2; exit 1 ;;
esac

echo "Building TSNetKit ($TARGET_OS/$GOARCH, $BUILD_MODE)..." >&2
(
  cd "$GO_DIR"
  CGO_ENABLED=1 \
  GOOS="$TARGET_OS" \
  GOARCH="$GOARCH" \
  CC="$CC_BIN" \
  "$GO_BIN" build \
    -buildmode="$BUILD_MODE" \
    -trimpath \
    -tags "$TSNETKIT_GO_TAGS" \
    -ldflags="-s -w" \
    -o "$OUT_FILE" \
    .
)
rm -f "${OUT_FILE%.*}.h"
ls -lh "$OUT_FILE" >&2
echo "$OUT_DIR"
