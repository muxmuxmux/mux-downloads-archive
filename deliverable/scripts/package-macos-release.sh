#!/bin/bash
# Create a verified release archive from the exact clean source checkout's built app.
set -euo pipefail
umask 077

root=$(cd "$(dirname "$0")/.." && pwd)
repo=$(dirname "$root")
version=${1:?Usage: package-macos-release.sh VERSION}
[[ "$version" =~ ^[1-9][0-9]*\.[0-9]+\.[0-9]+$ ]] || { echo "Use a macOS version such as 1.0.0." >&2; exit 1; }
[[ "$(uname -sm)" = "Darwin arm64" ]] || { echo "Use an Apple Silicon Mac." >&2; exit 1; }
: "${APPLE_SIGNING_IDENTITY:?Set the Developer ID Application signing identity.}"
: "${APPLE_TEAM_ID:?Set the Developer ID team ID.}"
: "${MUX_MACOS_NOTARY_PROFILE:?Set the authorized notarytool profile name.}"

revision=$(git -C "$repo" rev-parse HEAD)
if [[ -n $(git -C "$repo" status --porcelain) ]]; then
    echo "Use a clean release checkout." >&2
    exit 1
fi
built_app="$root/app/desktop/build/compose/binaries/main/app/mux.app"
info=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$built_app/Contents/Info.plist")
if [[ "$info" != "$version" ]]; then
    echo "Build with MUX_MACOS_VERSION=$version before packaging." >&2
    exit 1
fi
core_info=$(go version -m "$built_app/Contents/MacOS/libmost.dylib")
if ! grep -Eq "^[[:space:]]*build[[:space:]]+vcs\.revision=$revision$" <<<"$core_info" ||
   ! grep -Eq '^[[:space:]]*build[[:space:]]+vcs\.modified=false$' <<<"$core_info" ||
   ! grep -Eq '^[[:space:]]*build[[:space:]]+-tags=.*sqlite_fts5' <<<"$core_info"; then
    echo "The bundled Core must match this clean revision and include SQLite FTS5." >&2
    exit 1
fi

temp=$(mktemp -d "${TMPDIR:-/tmp}/mux-release.XXXXXXXX")
trap 'rm -rf "$temp"' EXIT
app="$temp/mux.app"
ditto "$built_app" "$app"
"$root/scripts/sign-macos-developer-id.sh" "$app"
notary=(--keychain-profile "$MUX_MACOS_NOTARY_PROFILE")
if [[ -n ${MUX_MACOS_SIGNING_KEYCHAIN:-} ]]; then
    notary+=(--keychain "$MUX_MACOS_SIGNING_KEYCHAIN")
fi
python3 "$root/scripts/smoke-macos.py" "$app"

ditto -c -k --keepParent "$app" "$temp/notary.zip"
if ! xcrun notarytool submit "$temp/notary.zip" "${notary[@]}" --wait --timeout 60m --output-format json > "$temp/notary.json"; then
    submission=$(/usr/bin/plutil -extract id raw "$temp/notary.json" 2>/dev/null || true)
    if [[ -n "$submission" ]]; then
        echo "Check Apple notarization submission $submission before retrying." >&2
    fi
    exit 1
fi
submission=$(/usr/bin/plutil -extract id raw "$temp/notary.json")
notary_status=$(/usr/bin/plutil -extract status raw "$temp/notary.json")
if [[ "$notary_status" != Accepted ]]; then
    echo "Apple notarization $submission returned $notary_status." >&2
    exit 1
fi
echo "Apple notarization accepted: $submission"
xcrun stapler staple "$app"

out="$root/build/macos/release"
archive="mux-$version-macos-arm64.zip"
mkdir -p "$out" "$temp/extracted"
ditto -c -k --sequesterRsrc --keepParent "$app" "$temp/$archive"
ditto -x -k "$temp/$archive" "$temp/extracted"
extracted="$temp/extracted/mux.app"
/usr/bin/codesign --verify --deep --strict "$extracted"
details=$(/usr/bin/codesign --display --verbose=4 "$extracted" 2>&1)
grep -Fxq 'Identifier=io.most.desktop' <<<"$details"
grep -Fq 'Authority=Developer ID Application:' <<<"$details"
grep -Fxq "TeamIdentifier=$APPLE_TEAM_ID" <<<"$details"
grep -Eq 'flags=.*runtime' <<<"$details"
xcrun stapler validate "$extracted"
if command -v syspolicy_check >/dev/null; then
    syspolicy_check distribution "$extracted"
else
    /usr/sbin/spctl --assess --type execute --verbose=2 "$extracted"
fi
(cd "$temp" && shasum -a 256 "$archive" > "$archive.sha256" && shasum -a 256 -c "$archive.sha256")
printf '%s\n' "$revision" > "$temp/$archive.source-revision"
mv "$temp/$archive" "$temp/$archive.sha256" "$temp/$archive.source-revision" "$out/"
printf '%s\n' "$out/$archive"
