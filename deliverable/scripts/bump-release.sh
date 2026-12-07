#!/bin/sh
# Move every connector to one new monthly release set together (they must share one mautrix-go),
# keep mautrix-meta's req replace in sync, check that the libsignal pin
# still matches mautrix-signal's, rebuild, test, and update deps.lock. Pins outside the release set
# (mautrix-discord's megadiscord branch, mautrix-twitter's main, the community Google Chat connector)
# and every fork replace in core/go.mod (github.com/muxmuxmux/...) keep their go.mod pins. A pin moves
# only when its *_COMMIT names another commit: of the fork when the module is replaced by one (LINE is
# always the muxmuxmux/line fork of github.com/beeper/line), else of the upstream repository.
# deps.lock keeps its curated comments and layout; scripts/deps-lock.py rewrites only the module lines
# whose go.mod pin moved and fails when a go.mod replace is missing from it.
# Usage: [DISCORD_COMMIT=<commit>] [TWITTER_COMMIT=<commit>] [LINE_COMMIT=<fork commit>]
#        [GOOGLECHAT_COMMIT=<commit>] bump-release.sh v0.2612.0
set -eu
TAG=${1:?usage: bump-release.sh <tag, e.g. v0.2612.0>}
ROOT=$(cd "$(dirname "$0")/.." && pwd)
PY=${PYTHON:-python3}
cd "$ROOT/core"
for r in whatsapp meta gmessages linkedin; do
  go mod edit -require "go.mau.fi/mautrix-$r@$TAG"
done
# Replace directives in dependencies do not propagate; copy mautrix-meta's.
go mod download "go.mau.fi/mautrix-meta@$TAG"
REQ=$(sed -n 's#^replace github.com/imroc/req/v3 => github.com/beeper/req/v3 \(.*\)#\1#p' "$(go env GOMODCACHE)/cache/download/go.mau.fi/mautrix-meta/@v/$TAG.mod")
[ -n "$REQ" ] && go mod edit -replace "github.com/imroc/req/v3=github.com/beeper/req/v3@$REQ"
# Move one pin to a commit: the fork's replace when go.mod replaces the module, else its requirement.
move_pin() {
  [ -n "$2" ] || return 0
  fork=$("$PY" -I "$ROOT/scripts/deps-lock.py" fork-of --gomod go.mod "$1")
  if [ -n "$fork" ]; then
    version=$(go mod download -json "$fork@$2" | "$PY" -I -c 'import json,sys; print(json.load(sys.stdin)["Version"])')
    go mod edit -replace "$1=$fork@$version"
  else
    go get "$1@$2"
  fi
}
move_pin go.mau.fi/mautrix-discord "${DISCORD_COMMIT:-}"
move_pin go.mau.fi/mautrix-twitter "${TWITTER_COMMIT:-}"
move_pin github.com/beeper/line "${LINE_COMMIT:-}"
move_pin github.com/Deniel9204/mautrix-googlechat "${GOOGLECHAT_COMMIT:-}"
go mod tidy
# mautrix-signal pins an exact libsignal release; build-libsignal.sh and the native section of
# deps.lock must follow it (new version, commit, tarball SHA-256 and Rust toolchain).
SIGDIR=$(go list -m -f '{{.Dir}}' go.mau.fi/mautrix-signal)
WANT=$(sed -n 's/^const Version = "v\(.*\)"$/\1/p' "$SIGDIR/pkg/libsignalgo/signalversion/version.go")
HAVE=$(sed -n 's/^LIBSIGNAL_VERSION=//p' "$ROOT/scripts/build-libsignal.sh")
if [ "$WANT" != "$HAVE" ]; then
  echo "mautrix-signal $TAG needs libsignal v$WANT; build-libsignal.sh pins v$HAVE. Update its pin and deps.lock, then rerun." >&2
  exit 1
fi
"$ROOT/scripts/build-libsignal.sh" host
go vet -tags goolm ./... && go test -tags goolm ./... && go build -tags goolm ./...

lock="$ROOT/deps.lock"
"$PY" -I "$ROOT/scripts/deps-lock.py" update --gomod go.mod --lock "$lock" --release-set "$TAG" --go-version "$(go env GOVERSION)"
git -C "$ROOT" diff --stat -- deps.lock core/go.mod core/go.sum
