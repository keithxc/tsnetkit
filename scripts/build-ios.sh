#!/usr/bin/env bash
# Build reusable TSNetKit.xcframework (iOS arm64 + iOS Simulator arm64).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
KIT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
GO_DIR="$KIT_ROOT/go"
HEADER_DIR="$KIT_ROOT/include"
source "$SCRIPT_DIR/ts-tags.sh"

BUILD_ROOT="${TSNETKIT_BUILD_ROOT:-${TMPDIR:-/tmp}/tsnetkit-ios-build}"
OUT_DIR="${TSNETKIT_OUT_DIR:-$BUILD_ROOT/output}"
GOMODCACHE="${GOMODCACHE:-$BUILD_ROOT/go-mod-cache}"
GOCACHE="${GOCACHE:-$BUILD_ROOT/go-build-cache}"
SLICES="${TSNETKIT_SLICES:-both}" # device | simulator | both

export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
export GOMODCACHE GOCACHE

mkdir -p "$BUILD_ROOT/wrappers" "$OUT_DIR" "$GOMODCACHE" "$GOCACHE"

GO_BIN="$(command -v go || true)"
if [[ -z "$GO_BIN" ]]; then
  exec nix shell nixpkgs#go -c bash "$0" "$@"
fi

make_cc_wrapper() {
  local name="$1" sdk="$2" min_flag="$3"
  local wrapper="$BUILD_ROOT/wrappers/$name"
  local sdk_path clang_bin
  sdk_path="$(xcrun --sdk "$sdk" --show-sdk-path)"
  clang_bin="$(xcrun --sdk "$sdk" --find clang)"
  cat > "$wrapper" <<EOF
#!/usr/bin/env bash
exec "$clang_bin" -arch arm64 -isysroot "$sdk_path" $min_flag "\$@"
EOF
  chmod +x "$wrapper"
  echo "$wrapper"
}

build_slice() {
  local name="$1" sdk="$2" min_flag="$3" extra_tags="$4"
  local out_dir="$BUILD_ROOT/$name"
  rm -rf "$out_dir"
  mkdir -p "$out_dir/headers"
  cp "$HEADER_DIR/tsnetkit_api.h" "$out_dir/headers/tsnetkit_api.h"

  local cc
  cc="$(make_cc_wrapper "cc-$name.sh" "$sdk" "$min_flag")"
  local tags="$TSNETKIT_GO_TAGS"
  if [[ -n "$extra_tags" ]]; then
    tags="$tags,$extra_tags"
  fi

  echo "Building TSNetKit ($name)..." >&2
  (
    cd "$GO_DIR"
    CGO_ENABLED=1 \
    GOOS=ios \
    GOARCH=arm64 \
    CC="$cc" \
    "$GO_BIN" build \
      -buildmode=c-archive \
      -trimpath \
      -tags "$tags" \
      -ldflags="-s -w" \
      -o "$out_dir/libtsnetkit.a" \
      .
  )
  ls -lh "$out_dir/libtsnetkit.a" >&2
}

XC_ARGS=()
if [[ "$SLICES" == "device" || "$SLICES" == "both" ]]; then
  build_slice "ios-arm64" "iphoneos" "-miphoneos-version-min=15.0" ""
  XC_ARGS+=(-library "$BUILD_ROOT/ios-arm64/libtsnetkit.a" -headers "$BUILD_ROOT/ios-arm64/headers")
fi
if [[ "$SLICES" == "simulator" || "$SLICES" == "both" ]]; then
  build_slice "ios-arm64-simulator" "iphonesimulator" "-mios-simulator-version-min=15.0" "ios_simulator"
  XC_ARGS+=(-library "$BUILD_ROOT/ios-arm64-simulator/libtsnetkit.a" -headers "$BUILD_ROOT/ios-arm64-simulator/headers")
fi

XCFRAMEWORK="$OUT_DIR/TSNetKit.xcframework"
rm -rf "$XCFRAMEWORK"
xcodebuild -create-xcframework "${XC_ARGS[@]}" -output "$XCFRAMEWORK" >&2
echo "$XCFRAMEWORK"
