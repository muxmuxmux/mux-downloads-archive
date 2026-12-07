#!/bin/sh
# Run with a graphical macOS session available.
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d /tmp/mux-email-webkit.XXXXXX)
trap 'rm -rf "$work"' EXIT
java_home=$(/usr/libexec/java_home -v 21)
xcrun clang -fobjc-arc -dynamiclib -mmacosx-version-min=13.0 \
    -I "$java_home/include" -I "$java_home/include/darwin" -framework AppKit -framework WebKit \
    "$root/mac/MacEmailWebView.m" -o "$work/libmux-email-webkit.dylib"
"$java_home/bin/javac" -d "$work" "$root/mac/tests/MacEmailNative.java"
"$java_home/bin/java" -cp "$work" io.most.shared.MacEmailNative "$work/libmux-email-webkit.dylib"
