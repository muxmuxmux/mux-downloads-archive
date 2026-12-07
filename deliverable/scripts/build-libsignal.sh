#!/bin/sh
# Build libsignal-ffi (Rust) as a static library for the Signal connector (chat-networks.md "Signal").
# mautrix-signal's pkg/libsignalgo links -lsignal_ffi through cgo; this script provides that archive.
#
# Usage: build-libsignal.sh [android|host]...   (default: android host)
#   android  aarch64-linux-android with the Android NDK (libmost.so)
#   host     this machine's target (go test on the host, and later the macOS build)
# Output: deliverable/build/third_party/libsignal-ffi/<rust target>/libsignal_ffi.a and VERSION, where
# core/networks/signal_link.go finds it (-L), so a plain `go build` or `go test` in core links it.
#
# The pin must match the libsignal submodule of the pinned mautrix-signal release (deps.lock):
# mautrix-signal v0.2611.0 -> libsignal v0.106.1 (commit 904c8dc8216073b078a5f2f5090e3da8382e6a92),
# which pins its Rust toolchain (rust-toolchain: 1.98.1). The release tarball is downloaded once into
# deliverable/build/third_party and checked against its SHA-256; cargo builds with --locked, so
# every crate comes from libsignal's own Cargo.lock. A finished archive is reused until the pin
# changes.
#
# Requirements: rustup (Homebrew's cargo ignores the rust-toolchain pin), the pinned toolchain with
# the aarch64-linux-android target, cmake and the Android NDK 27.1.
set -eu

LIBSIGNAL_VERSION=0.106.1
LIBSIGNAL_COMMIT=904c8dc8216073b078a5f2f5090e3da8382e6a92
LIBSIGNAL_SHA256=9287efdd196eb4ebb0f9b41e0e232ec1b7202e7b40a2f5b8846097cf1865b5be
RUST_TOOLCHAIN=1.98.1

ROOT=$(cd "$(dirname "$0")/.." && pwd)
TP=$ROOT/build/third_party
SRC=$TP/libsignal-$LIBSIGNAL_VERSION
OUT=$TP/libsignal-ffi
SDK=${ANDROID_HOME:-$HOME/Library/Android/sdk}
export ANDROID_NDK_HOME=${ANDROID_NDK_HOME:-$SDK/ndk/27.1.12297006}
export PATH=$HOME/.cargo/bin:$PATH

if ! command -v rustup >/dev/null 2>&1; then
  echo "build-libsignal: rustup is required (https://rustup.rs); Homebrew's cargo ignores the toolchain pin" >&2
  exit 1
fi

fetch_source() {
  [ -f "$SRC/.most-verified" ] && return 0
  mkdir -p "$TP/dl"
  archive=$TP/dl/libsignal-v$LIBSIGNAL_VERSION.tar.gz
  [ -f "$archive" ] || curl -fsSL -o "$archive" \
    "https://github.com/signalapp/libsignal/archive/refs/tags/v$LIBSIGNAL_VERSION.tar.gz"
  sum=$(shasum -a 256 "$archive" | cut -d' ' -f1)
  if [ "$sum" != "$LIBSIGNAL_SHA256" ]; then
    echo "build-libsignal: SHA-256 mismatch for $archive: $sum" >&2
    rm -f "$archive"
    exit 1
  fi
  rm -rf "$SRC"
  tar xzf "$archive" -C "$TP"
  tc=$(cat "$SRC/rust-toolchain")
  if [ "$tc" != "$RUST_TOOLCHAIN" ]; then
    echo "build-libsignal: libsignal pins toolchain $tc, script expects $RUST_TOOLCHAIN" >&2
    exit 1
  fi
  touch "$SRC/.most-verified"
}

# libsignalgo links -lstdc++, which the NDK's clang turns into -lc++, and the NDK resolves that to
# libc++_shared.so. This linker script, found first on the -L path, makes it the static libc++
# instead, as libsignal's own Android build does, so the APK needs no libc++_shared.so.
android_libcxx() {
  mkdir -p "$OUT/aarch64-linux-android"
  echo 'INPUT(-lc++_static -lc++abi)' > "$OUT/aarch64-linux-android/libc++.a"
}

build_target() {
  target=$1
  dest=$OUT/$target/libsignal_ffi.a
  cached=
  case "$target" in
    *-apple-darwin)
      if [ -n "${MUX_MACOS_LIBSIGNAL_CACHE:-}" ]; then
        cached="$MUX_MACOS_LIBSIGNAL_CACHE/$LIBSIGNAL_COMMIT/$RUST_TOOLCHAIN/$target/libsignal_ffi.a"
      fi
      ;;
  esac
  if [ ! -f "$dest" ] && [ -n "$cached" ] && [ -f "$cached" ]; then
    mkdir -p "$OUT/$target"
    cp "$cached" "$dest"
    echo "$LIBSIGNAL_VERSION" > "$OUT/$target/VERSION"
  fi
  if [ -f "$dest" ] && [ "$(cat "$OUT/$target/VERSION" 2>/dev/null)" = "$LIBSIGNAL_VERSION" ]; then
    echo "libsignal-ffi $LIBSIGNAL_VERSION $target: cached $dest"
  else
    compile_target "$target" "$dest"
  fi
  if [ -n "$cached" ] && [ ! -f "$cached" ]; then
    mkdir -p "$(dirname "$cached")"
    pending=$(mktemp "$cached.XXXXXX")
    cp "$dest" "$pending"
    mv "$pending" "$cached"
  fi
}

compile_target() {
  target=$1
  dest=$2
  fetch_source
  rustup toolchain list | grep -q "^$RUST_TOOLCHAIN" || rustup toolchain install --profile minimal "$RUST_TOOLCHAIN"
  rustup target add --toolchain "$RUST_TOOLCHAIN" "$target"
  echo "libsignal-ffi $LIBSIGNAL_VERSION $target: building (several minutes)"
  (
    cd "$SRC"
    export CARGO_TARGET_DIR="$TP/libsignal-target"
    export RUSTC_WRAPPER=""
    case "$target" in
      *-linux-android)
        # The size settings of libsignal's own Android build (java/build_jni.sh): opt-level s, fat
        # Rust LTO, small BoringSSL tables, the 64-bit curve25519 backend. The C code is not
        # LTO-compiled, so the archive holds machine code that Go's external linker can use as is.
        # libc++ is left for the final link (-bundle), where android_libcxx makes it static.
        case "$(uname -s)" in Darwin) host=darwin-x86_64 ;; *) host=linux-x86_64 ;; esac
        bin=$ANDROID_NDK_HOME/toolchains/llvm/prebuilt/$host/bin
        export CC_aarch64_linux_android="$bin/aarch64-linux-android29-clang"
        export CXX_aarch64_linux_android="$bin/aarch64-linux-android29-clang++"
        export AR_aarch64_linux_android="$bin/llvm-ar"
        export TARGET_AR="$bin/llvm-ar"
        export CARGO_TARGET_AARCH64_LINUX_ANDROID_LINKER="$bin/aarch64-linux-android29-clang"
        export CFLAGS="-DOPENSSL_SMALL"
        export CXXFLAGS="-DOPENSSL_SMALL"
        export BORING_BSSL_RUST_CPPLIB="static:-bundle=c++"
        export CARGO_PROFILE_RELEASE_OPT_LEVEL=s
        export CARGO_PROFILE_RELEASE_LTO=fat
        export CARGO_PROFILE_RELEASE_CODEGEN_UNITS=1
        export RUSTFLAGS='--cfg curve25519_dalek_bits="64"'
        ;;
      *-apple-darwin)
        # Objects for the oldest macOS Go supports, not the build machine's, so linking warns of
        # no newer-version objects.
        export MACOSX_DEPLOYMENT_TARGET=12.0
        ;;
    esac
    cargo "+$RUST_TOOLCHAIN" build --locked -p libsignal-ffi --profile=release --target "$target"
  )
  mkdir -p "$OUT/$target"
  cp "$TP/libsignal-target/$target/release/libsignal_ffi.a" "$dest.tmp"
  mv "$dest.tmp" "$dest"
  echo "$LIBSIGNAL_VERSION" > "$OUT/$target/VERSION"
  # The cargo target directory holds gigabytes of intermediates; the archive is all the build needs.
  rm -rf "$TP/libsignal-target"
  ls -l "$dest"
}

host_target() {
  case "$(uname -s)-$(uname -m)" in
    Darwin-arm64) echo aarch64-apple-darwin ;;
    Darwin-x86_64) echo x86_64-apple-darwin ;;
    Linux-x86_64) echo x86_64-unknown-linux-gnu ;;
    Linux-aarch64) echo aarch64-unknown-linux-gnu ;;
    *) echo "build-libsignal: unsupported host $(uname -s)-$(uname -m)" >&2; exit 1 ;;
  esac
}

[ $# -gt 0 ] || set -- android host
for t in "$@"; do
  case "$t" in
    android) build_target aarch64-linux-android; android_libcxx ;;
    host) build_target "$(host_target)" ;;
    *) echo "build-libsignal: unknown target $t (android|host)" >&2; exit 2 ;;
  esac
done
