#!/bin/sh
# Cross-compile the Go core into libmost.so for android/arm64-v8a.
# Output: deliverable/build/core-android/jniLibs/arm64-v8a/libmost.so and include/libmost.h
set -eu

ROOT=$(cd "$(dirname "$0")/.." && pwd)
SDK=${ANDROID_HOME:-$HOME/Library/Android/sdk}
export ANDROID_NDK_HOME=${ANDROID_NDK_HOME:-$SDK/ndk/27.1.12297006}
case "$(uname -s)" in
  Darwin) HOST=darwin-x86_64 ;;
  *) HOST=linux-x86_64 ;;
esac
BIN=$ANDROID_NDK_HOME/toolchains/llvm/prebuilt/$HOST/bin
TAGS=goolm,sqlite_fts5
case "${1:-}" in
  "") OUT=$ROOT/build/core-android; set -- ;;
  fdroid)
    OUT=$ROOT/build/core-android-fdroid
    TAGS=$TAGS,no_line
    export GOTOOLCHAIN=local
    if [ "$(go env GOVERSION)" != "go1.27.3" ]; then
      echo "F-Droid requires Go 1.27.3 (see deliverable/core/go.mod)" >&2
      exit 1
    fi
    set -- -mod=readonly
    ;;
  *) echo "Usage: $0 [fdroid]" >&2; exit 2 ;;
esac
mkdir -p "$OUT/jniLibs/arm64-v8a" "$OUT/include"

# The Signal connector links the Rust libsignal-ffi; core/networks/signal_link.go finds it.
"$ROOT/scripts/build-libsignal.sh" android

cd "$ROOT/core"
# goolm: no libolm. sqlite_fts5: the FTS5 index. The soname keeps the JNI shim's DT_NEEDED portable;
# 16 KB page alignment keeps the library loadable on 16 KB-page devices.
GOOS=android GOARCH=arm64 CGO_ENABLED=1 CC="$BIN/aarch64-linux-android29-clang" \
  go build -trimpath -buildmode=c-shared "$@" -tags "$TAGS" \
  -ldflags='-s -w -extldflags=-Wl,-soname,libmost.so,-z,max-page-size=16384' \
  -o "$OUT/jniLibs/arm64-v8a/libmost.so" ./libmost
mv "$OUT/jniLibs/arm64-v8a/libmost.h" "$OUT/include/libmost.h"
ls -l "$OUT/jniLibs/arm64-v8a/libmost.so"
