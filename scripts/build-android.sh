#!/usr/bin/env bash
# Build 16 KB page-aligned Android shared libraries (libtsnetkit.so + libtsnetkit_jni.so)
# for arm64-v8a (and optional x86_64) using Android NDK clang.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
KIT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
GO_DIR="$KIT_ROOT/go"
HEADER_DIR="$KIT_ROOT/include"
JNI_SRC="$KIT_ROOT/bindings/android/jni/tsnetkit_jni.c"
source "$SCRIPT_DIR/ts-tags.sh"

BUILD_ROOT="${TSNETKIT_BUILD_ROOT:-${TMPDIR:-/tmp}/tsnetkit-android-build}"
OUT_DIR="${TSNETKIT_OUT_DIR:-$BUILD_ROOT/output}"
GOMODCACHE="${GOMODCACHE:-$BUILD_ROOT/go-mod-cache}"
GOCACHE="${GOCACHE:-$BUILD_ROOT/go-build-cache}"
ABIS="${TSNETKIT_ANDROID_ABIS:-arm64-v8a}"
API_LEVEL="${TSNETKIT_ANDROID_API:-26}"

export GOMODCACHE GOCACHE

ANDROID_NDK="${ANDROID_NDK_HOME:-${ANDROID_NDK_ROOT:-}}"
if [[ -z "$ANDROID_NDK" && -n "${ANDROID_SDK_ROOT:-}" && -d "$ANDROID_SDK_ROOT/ndk" ]]; then
  ANDROID_NDK="$(ls -1d "$ANDROID_SDK_ROOT"/ndk/* 2>/dev/null | sort -V | tail -n 1 || true)"
fi
if [[ -z "$ANDROID_NDK" || ! -d "$ANDROID_NDK" ]]; then
  echo "ERROR: Set ANDROID_NDK_HOME or ANDROID_SDK_ROOT with an installed NDK." >&2
  exit 1
fi

HOST_TAG=""
case "$(uname -s)-$(uname -m)" in
  Darwin-*) HOST_TAG="darwin-x86_64" ;;
  Linux-x86_64) HOST_TAG="linux-x86_64" ;;
  *) echo "Unsupported host $(uname -s)-$(uname -m)" >&2; exit 1 ;;
esac
TOOLCHAIN="$ANDROID_NDK/toolchains/llvm/prebuilt/$HOST_TAG/bin"

GO_BIN="$(command -v go || true)"
if [[ -z "$GO_BIN" ]]; then
  exec nix shell nixpkgs#go -c bash "$0" "$@"
fi

mkdir -p "$BUILD_ROOT" "$OUT_DIR" "$GOMODCACHE" "$GOCACHE"

for abi in $ABIS; do
  case "$abi" in
    arm64-v8a)
      GOARCH="arm64"
      CC="$TOOLCHAIN/aarch64-linux-android${API_LEVEL}-clang"
      ;;
    x86_64)
      GOARCH="amd64"
      CC="$TOOLCHAIN/x86_64-linux-android${API_LEVEL}-clang"
      ;;
    armeabi-v7a)
      GOARCH="arm"
      CC="$TOOLCHAIN/armv7a-linux-androideabi${API_LEVEL}-clang"
      ;;
    *)
      echo "Unsupported Android ABI: $abi" >&2
      exit 1
      ;;
  esac

  ABI_OUT="$OUT_DIR/jniLibs/$abi"
  mkdir -p "$ABI_OUT"
  echo "Building TSNetKit Android ($abi)..." >&2
  (
    cd "$GO_DIR"
    CGO_ENABLED=1 \
    GOOS=android \
    GOARCH="$GOARCH" \
    CC="$CC" \
    CGO_LDFLAGS="-Wl,-z,max-page-size=16384" \
    "$GO_BIN" build \
      -buildmode=c-shared \
      -trimpath \
      -tags "$TSNETKIT_GO_TAGS" \
      -ldflags="-s -w -extldflags=-Wl,-z,max-page-size=16384" \
      -o "$ABI_OUT/libtsnetkit.so" \
      .
  )
  # Compile thin JNI shim linked against libtsnetkit.so (also 16 KB aligned).
  "$CC" -shared -fPIC -O2 \
    -I"$HEADER_DIR" \
    -Wl,-z,max-page-size=16384 \
    -Wl,-soname,libtsnetkit_jni.so \
    "$JNI_SRC" \
    -L"$ABI_OUT" -ltsnetkit -llog \
    -o "$ABI_OUT/libtsnetkit_jni.so"
  rm -f "$ABI_OUT/libtsnetkit.h"
  ls -lh "$ABI_OUT/libtsnetkit.so" "$ABI_OUT/libtsnetkit_jni.so" >&2
done

mkdir -p "$OUT_DIR/include"
cp "$HEADER_DIR/tsnetkit_api.h" "$OUT_DIR/include/tsnetkit_api.h"
echo "$OUT_DIR"
