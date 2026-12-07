#!/bin/sh
# Host-side check of the C ABI and the Android JNI shim: builds libmost.dylib and the shim for macOS
# and drives them from a JVM. No network logins happen (no accounts exist in the temp data dir).
set -eu
ROOT=$(cd "$(dirname "$0")/.." && pwd)
WORK=${1:-$(mktemp -d)}
mkdir -p "$WORK/lib" "$WORK/classes" "$WORK/data"
JAVA_HOME=${JAVA_HOME:-$(/usr/libexec/java_home)}

(cd "$ROOT/core" && go build -buildmode=c-shared -tags goolm,sqlite_fts5 -o "$WORK/lib/libmost.dylib" ./libmost)
install_name_tool -id @rpath/libmost.dylib "$WORK/lib/libmost.dylib"
cc -shared -o "$WORK/lib/libmost_jni.dylib" "$ROOT/app/android/src/main/cpp/most_jni.c" \
  -I"$WORK/lib" -I"$JAVA_HOME/include" -I"$JAVA_HOME/include/darwin" \
  -L"$WORK/lib" -lmost -Wl,-rpath,"$WORK/lib"
javac -d "$WORK/classes" "$ROOT/scripts/abi-smoke/io/most/app/MostNative.java"
java -Djava.library.path="$WORK/lib" -cp "$WORK/classes" io.most.app.MostNative "$WORK/data"
