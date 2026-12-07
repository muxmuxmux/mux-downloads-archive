#!/bin/sh
# Build the unsigned Android F-Droid edition from the current source tree.
set -eu

ROOT=$(CDPATH='' cd "$(dirname "$0")/.." && pwd)
export ANDROID_HOME="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-}}"
: "${ANDROID_HOME:?Set ANDROID_HOME to the Android SDK directory}"
export ANDROID_NDK_HOME="$ANDROID_HOME/ndk/27.1.12297006"

"$ROOT/scripts/build-core-android.sh" fdroid
cd "$ROOT/app"
./gradlew --no-daemon -PmuxFdroid=true "$@" :android:assembleRelease
APK=$ROOT/app/android/build/fdroid/outputs/apk/release/android-release-unsigned.apk
test -f "$APK"
printf '%s\n' "$APK"
