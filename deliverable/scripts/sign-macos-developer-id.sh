#!/bin/bash
# Sign a staged mux.app with the existing Developer ID identity.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
app=${1:?Usage: sign-macos-developer-id.sh PATH_TO_MUX_APP}
: "${APPLE_SIGNING_IDENTITY:?Set the local Developer ID Application certificate identity.}"
: "${APPLE_TEAM_ID:?Set the local Developer ID team ID.}"
[[ "$APPLE_TEAM_ID" =~ ^[A-Z0-9]{10}$ ]] || { echo "Invalid Developer ID team." >&2; exit 1; }
[[ -d "$app" && ! -L "$app" ]] || { echo "Expected an app bundle directory." >&2; exit 1; }
source_info="$app/Contents/Info.plist"
if /usr/libexec/PlistBuddy -c 'Print :LSMinimumSystemVersion' "$source_info" >/dev/null 2>&1; then
    /usr/libexec/PlistBuddy -c 'Set :LSMinimumSystemVersion 13.0' "$source_info"
else
    /usr/libexec/PlistBuddy -c 'Add :LSMinimumSystemVersion string 13.0' "$source_info"
fi
launcher=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleExecutable' "$source_info")
entitlements="$root/mac/JvmSigningEntitlements.plist"
host="$app/Contents/MacOS/mux-host"
host_entitlements="$root/mac/HostSigningEntitlements.plist"
sign=(/usr/bin/codesign --force --sign "$APPLE_SIGNING_IDENTITY" --options runtime --timestamp)
if [[ -n ${MUX_MACOS_SIGNING_KEYCHAIN:-} ]]; then
    sign+=(--keychain "$MUX_MACOS_SIGNING_KEYCHAIN")
fi

# The Compose JVM loads JNI libraries extracted from its JARs and runs JIT code. Its launcher
# alone receives JVM exceptions. The app and native host carry source privacy entitlements.
while IFS= read -r -d '' item; do
    if [[ "$item" == "$app/Contents/MacOS/$launcher" ]]; then
        continue
    fi
    if [[ "$item" == "$host" ]]; then
        "${sign[@]}" --entitlements "$host_entitlements" "$item"
    elif [[ $(file -b "$item") == Mach-O* ]]; then
        "${sign[@]}" "$item"
    fi
done < <(find "$app/Contents" -type f -print0)

while IFS= read -r -d '' bundle; do
    "${sign[@]}" "$bundle"
done < <(find "$app/Contents" -depth -type d \( -name '*.app' -o -name '*.framework' -o -name '*.xpc' -o -name '*.bundle' \) -print0)
"${sign[@]}" "$app/Contents/runtime"
"${sign[@]}" --entitlements "$entitlements" "$app"

inspect_signature() {
    local bundle=$1 details
    /usr/bin/codesign --verify --deep --strict "$bundle"
    details=$(/usr/bin/codesign --display --verbose=4 "$bundle" 2>&1)
    grep -Fxq 'Identifier=io.most.desktop' <<<"$details"
    grep -Fq 'Authority=Developer ID Application:' <<<"$details"
    grep -Fxq "TeamIdentifier=$APPLE_TEAM_ID" <<<"$details"
    grep -Eq 'flags=.*runtime' <<<"$details"
}
inspect_signature "$app"
for member in mux-host mux-auth libmost.dylib libmux-email-webkit.dylib; do
    details=$(/usr/bin/codesign --display --verbose=4 "$app/Contents/MacOS/$member" 2>&1)
    grep -Fxq "TeamIdentifier=$APPLE_TEAM_ID" <<<"$details"
    grep -Eq 'flags=.*runtime' <<<"$details"
done

entitlement_readback=$(mktemp -t mux-entitlements)
trap 'rm -f "$entitlement_readback"' EXIT
for member in "$app" "$host"; do
    /usr/bin/codesign --display --xml --entitlements - "$member" >"$entitlement_readback"
    for key in addressbook calendars photos-library; do
        value=$(/usr/libexec/PlistBuddy -c "Print :com.apple.security.personal-information.$key" "$entitlement_readback")
        [[ "$value" == true ]]
    done
done

/usr/bin/codesign --display --xml --entitlements - "$app" >"$entitlement_readback"
[[ $(/usr/libexec/PlistBuddy -c "Print :com.apple.security.device.camera" "$entitlement_readback") == true ]]
