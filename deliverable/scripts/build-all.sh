#!/bin/sh
# Full build: the Signal connector's libsignal-ffi, host tests and build of the Go core, the Android
# libmost.so, then the debug APK, the shared UI unit tests and the Android app's unit tests. Needs
# rustup (build-libsignal.sh).
# The APK's build also regenerates the open-source licences list and NOTICE's component list
# (the :android generateLicenses task, scripts/gen-licenses.py).
# Output: deliverable/app/android/build/outputs/apk/debug/android-debug.apk
set -eu
ROOT=$(cd "$(dirname "$0")/.." && pwd)
SDK=${ANDROID_HOME:-$HOME/Library/Android/sdk}

"$ROOT/scripts/go-cache-guard.sh"
echo "== libsignal-ffi (host; cached after the first build)"
"$ROOT/scripts/build-libsignal.sh" host
echo "== go test (host)"
(cd "$ROOT/core" && go vet -tags goolm ./... && go test -tags goolm ./... && go build -tags goolm ./...)
echo "== libmost.so (android/arm64)"
"$ROOT/scripts/build-core-android.sh"
echo "== assembleDebug"
[ -f "$ROOT/app/local.properties" ] || echo "sdk.dir=$SDK" > "$ROOT/app/local.properties"
(cd "$ROOT/app" && ./gradlew --no-daemon clean assembleDebug :shared:testDebugUnitTest :android:testDebugUnitTest)
ls -l "$ROOT/app/android/build/outputs/apk/debug/"
