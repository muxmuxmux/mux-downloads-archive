#!/bin/sh
# Build a local ad-hoc signed Apple Silicon app image.
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
output="$root/build/macos"
app="$root/app/desktop/build/compose/binaries/main/app/mux.app"
[ "$(uname -sm)" = "Darwin arm64" ] || { echo "Use an Apple Silicon Mac."; exit 1; }
export JAVA_HOME=$(/usr/libexec/java_home -v 21)
export ANDROID_HOME=${ANDROID_HOME:-"$HOME/Library/Android/sdk"}
mkdir -p "$output"
"$root/scripts/go-cache-guard.sh"
MUX_MACOS_LIBSIGNAL_CACHE=${MUX_MACOS_LIBSIGNAL_CACHE:-"$HOME/Library/Caches/mux/libsignal-ffi"} \
    "$root/scripts/build-libsignal.sh" host

(cd "$root/core" && CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=13.0 \
    CGO_CFLAGS=-mmacosx-version-min=13.0 CGO_LDFLAGS=-mmacosx-version-min=13.0 \
    go build -tags 'goolm sqlite_fts5' -buildmode=c-shared -o "$output/libmost.dylib" ./libmost)
install_name_tool -id @rpath/libmost.dylib "$output/libmost.dylib"
xcrun clang -target arm64-apple-macos13.0 -fobjc-arc -I "$output" \
    -c "$root/mac/HostNotifications.m" -o "$output/HostNotifications.o"
xcrun swiftc -swift-version 5 -target arm64-apple-macos13.0 \
    -import-objc-header "$root/mac/HostNotifications.h" -I "$output" -L "$output" -lmost \
    "$output/HostNotifications.o" \
    -Xlinker -rpath -Xlinker @executable_path -o "$output/mux-host" "$root/mac/Host.swift" \
    "$root/mac/MacContactsSource.swift" "$root/mac/MacContactsWrites.swift" "$root/mac/MacCalendarSource.swift" \
    "$root/mac/MacMessagesSource.swift" "$root/mac/MacSystemSources.swift" \
    "$root/mac/MacPhotosSource.swift" "$root/mac/MacPhoneTools.swift" "$root/mac/MacRequestNotifications.swift" "$root/mac/SecretStoreKey.swift"

xcrun swiftc -swift-version 5 -target arm64-apple-macos13.0 -parse-as-library -D MUX_AUTH_SELF_TEST \
    -o "$output/mux-auth" "$root/mac/CookieAuth.swift"

for source in MacEmailWebView MacProviderBrowser MacWindowSharing MacQrCapture; do
    xcrun clang -target arm64-apple-macos13.0 -fobjc-arc -c \
        -I "$JAVA_HOME/include" -I "$JAVA_HOME/include/darwin" \
        -o "$output/$source.o" "$root/mac/$source.m"
done
xcrun swiftc -swift-version 5 -target arm64-apple-macos13.0 -parse-as-library -emit-library \
    -Xlinker -install_name -Xlinker @rpath/libmux-email-webkit.dylib \
    -o "$output/libmux-email-webkit.dylib" "$root/mac/CookieAuth.swift" \
    "$output/MacEmailWebView.o" "$output/MacProviderBrowser.o" "$output/MacWindowSharing.o" "$output/MacQrCapture.o" \
    -framework AVFoundation -framework Vision -framework CoreImage -framework CoreVideo -framework CoreMedia -framework CoreGraphics

(cd "$root/app" && ./gradlew --no-daemon --max-workers=2 -PmuxDesktopOnly :desktop:createDistributable)
/usr/libexec/PlistBuddy -c "Merge '$root/mac/SystemSourcesInfo.plist'" "$app/Contents/Info.plist"
mkdir -p "$app/Contents/Library/LaunchAgents"
cp "$output/mux-host" "$output/mux-auth" "$output/libmost.dylib" "$output/libmux-email-webkit.dylib" "$app/Contents/MacOS/"
cp "$root/mac/io.most.desktop.host.plist" "$app/Contents/Library/LaunchAgents/"
codesign --force --sign - "$app/Contents/MacOS/libmost.dylib"
codesign --force --sign - "$app/Contents/MacOS/libmux-email-webkit.dylib"
codesign --force --sign - "$app/Contents/MacOS/mux-host"
codesign --force --sign - "$app/Contents/MacOS/mux-auth"
codesign --force --sign - "$app"
codesign --verify --deep --strict "$app"
echo "$app"
