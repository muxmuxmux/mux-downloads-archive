#!/bin/bash
set -euo pipefail
umask 077

stage=${1:?Need Android build stage}
out=${2:?Need Android output directory}
source=${3:?Need reviewed source archive}
digest=${4:?Need reviewed source SHA-256}
version=${5:?Need release version}
code=${6:?Need release version code}
sdk="${ANDROID_HOME:?Need Android SDK}/build-tools/36.0.0"
script=$(cd "$(dirname "$0")" && pwd)
for name in MUX_DIRECT_KEYSTORE MUX_DIRECT_KEYSTORE_PASSWORD MUX_DIRECT_KEY_ALIAS MUX_DIRECT_CERT_SHA256 \
    MUX_PLAY_UPLOAD_KEYSTORE MUX_PLAY_UPLOAD_PASSWORD MUX_PLAY_UPLOAD_ALIAS MUX_PLAY_UPLOAD_CERT_SHA256; do
    if [[ -z "${!name}" ]]; then
        printf 'Missing signing configuration %s\n' "$name" >&2
        exit 1
    fi
done
debug_cert=313ba133c565062a4151a30a03c074a3f78d95b3ea11a4ce1148579db288badc
for cert in "$MUX_DIRECT_CERT_SHA256" "$MUX_PLAY_UPLOAD_CERT_SHA256"; do
    [[ "$cert" =~ ^[a-f0-9]{64}$ && "$cert" != "$debug_cert" ]]
done
signing=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/mux-signing.XXXXXXXX")
trap 'rm -rf "$signing"' EXIT
printf '%s' "$MUX_DIRECT_KEYSTORE" | base64 --decode > "$signing/direct.p12"
printf '%s' "$MUX_PLAY_UPLOAD_KEYSTORE" | base64 --decode > "$signing/play.p12"
unset MUX_DIRECT_KEYSTORE MUX_PLAY_UPLOAD_KEYSTORE

"$sdk/zipalign" -P 16 -f 4 "$stage/mux-unsigned.apk" "$signing/aligned.apk"
"$sdk/apksigner" sign --ks "$signing/direct.p12" --ks-key-alias "$MUX_DIRECT_KEY_ALIAS" \
    --ks-pass env:MUX_DIRECT_KEYSTORE_PASSWORD --key-pass env:MUX_DIRECT_KEYSTORE_PASSWORD \
    --out "$out/mux-android-arm64.apk" "$signing/aligned.apk"
python3 "$script/mux-apk.py" verify --source "$source" --source-sha256 "$digest" \
    --version-code "$code" --version-name "$version" --build-tools "$sdk" --stage "$stage" \
    --apk "$out/mux-android-arm64.apk" --cert-sha256 "$MUX_DIRECT_CERT_SHA256"
python3 "$script/check-release-android.py" direct "$out/mux-android-arm64.apk" "$version" "$code" "$sdk"

LC_ALL=C jarsigner -keystore "$signing/play.p12" -storetype PKCS12 \
    -storepass:env MUX_PLAY_UPLOAD_PASSWORD -keypass:env MUX_PLAY_UPLOAD_PASSWORD \
    -signedjar "$out/mux-play.aab" "$out/mux-play-unsigned.aab" "$MUX_PLAY_UPLOAD_ALIAS"
/usr/bin/env LC_ALL=C jarsigner -verify "$out/mux-play.aab"
cert=$(LC_ALL=C keytool -printcert -jarfile "$out/mux-play.aab" |
    awk -F': ' '/SHA256: / { gsub(/:/, "", $2); print tolower($2) }')
test "$cert" = "$MUX_PLAY_UPLOAD_CERT_SHA256"
python3 "$script/check-release-android.py" play "$out/mux-play.aab" "$version" "$code" "$sdk" \
    "$RUNNER_TEMP/bundletool.jar" --unsigned-bundle "$out/mux-play-unsigned.aab"
rm -f "$out/mux-direct-unsigned.apk" "$out/mux-play-unsigned.aab"
