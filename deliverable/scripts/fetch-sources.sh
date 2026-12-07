#!/bin/sh
# Clone the pinned bridge sources into deliverable/third_party for reading only.
# The build itself uses the Go module proxy (hashes in core/go.sum); these clones are never modified
# or built from. Usage: fetch-sources.sh [tag]   (default: the release set in deps.lock)
set -eu
ROOT=$(cd "$(dirname "$0")/.." && pwd)
TAG=${1:-$(sed -n 's/^# release_set: //p' "$ROOT/deps.lock")}
mkdir -p "$ROOT/third_party"
meta_fork=https://github.com/muxmuxmux/meta
meta_commit=$(awk -v url="$meta_fork" '$NF == url { print $(NF-1) }' "$ROOT/deps.lock")
for r in whatsapp meta gmessages linkedin; do
  [ "$r" != meta ] || [ -z "$meta_commit" ] || continue
  dir="$ROOT/third_party/mautrix-$r"
  [ -d "$dir" ] || git clone -q "https://github.com/mautrix/$r" "$dir"
  git -C "$dir" fetch -q --tags
  git -C "$dir" -c advice.detachedHead=false checkout -q "$TAG"
  echo "mautrix-$r $(git -C "$dir" rev-parse HEAD)"
done
if [ -n "$meta_commit" ]; then
  dir="$ROOT/third_party/mux-meta"
  [ -d "$dir" ] || git clone -q "$meta_fork" "$dir"
  git -C "$dir" fetch -q "$meta_fork" "$meta_commit"
  git -C "$dir" -c advice.detachedHead=false checkout -q "$meta_commit"
  echo "mux-meta $(git -C "$dir" rev-parse HEAD)"
fi
# Slack status and Signal stories use commit-pinned forks.
for repo in slack slackgo signal; do
  url="https://github.com/muxmuxmux/$repo"
  commit=$(awk -v url="$url" '$NF == url { print $(NF-1) }' "$ROOT/deps.lock")
  dir="$ROOT/third_party/mux-$repo"
  [ -d "$dir" ] || git clone -q "$url" "$dir"
  git -C "$dir" fetch -q origin "$commit"
  git -C "$dir" -c advice.detachedHead=false checkout -q "$commit"
  echo "mux-$repo $(git -C "$dir" rev-parse HEAD)"
done

# The Telegram story-update fork is pinned independently of the release set.
TELEGRAM=$(sed -n 's#^github.com/muxmuxmux/telegram  *[^ ]*  *\([0-9a-f]\{40\}\) .*#\1#p' "$ROOT/deps.lock")
dir="$ROOT/third_party/mautrix-telegram"
[ -d "$dir" ] || git clone -q https://github.com/muxmuxmux/telegram "$dir"
git -C "$dir" fetch -q https://github.com/muxmuxmux/telegram "$TELEGRAM"
git -C "$dir" -c advice.detachedHead=false checkout -q "$TELEGRAM"
echo "mautrix-telegram $(git -C "$dir" rev-parse HEAD)"
# Discord is a branch-commit pin (deps.lock "branch_pin"), not part of the release set.
DISCORD=$(sed -n 's#^go.mau.fi/mautrix-discord  *[^ ]*  *\([0-9a-f]\{40\}\) .*#\1#p' "$ROOT/deps.lock")
dir="$ROOT/third_party/mautrix-discord"
[ -d "$dir" ] || git clone -q "https://github.com/mautrix/discord" "$dir"
git -C "$dir" fetch -q origin megadiscord
git -C "$dir" -c advice.detachedHead=false checkout -q "$DISCORD"
echo "mautrix-discord $(git -C "$dir" rev-parse HEAD)"
# X is a main-commit pin (deps.lock "branch_pin"), not part of the release set.
TWITTER=$(sed -n 's#^go.mau.fi/mautrix-twitter  *[^ ]*  *\([0-9a-f]\{40\}\) .*#\1#p' "$ROOT/deps.lock")
dir="$ROOT/third_party/mautrix-twitter"
[ -d "$dir" ] || git clone -q "https://github.com/mautrix/twitter" "$dir"
git -C "$dir" fetch -q origin main
git -C "$dir" -c advice.detachedHead=false checkout -q "$TWITTER"
echo "mautrix-twitter $(git -C "$dir" rev-parse HEAD)"
# LINE uses the mux profile status fork.
LINE=$(sed -n 's#^github.com/muxmuxmux/line  *[^ ]*  *\([0-9a-f]\{40\}\) .*#\1#p' "$ROOT/deps.lock")
dir="$ROOT/third_party/beeper-line"
line_repo=https://github.com/muxmuxmux/line
[ -d "$dir" ] || git clone -q "$line_repo" "$dir"
git -C "$dir" fetch -q "$line_repo" "$LINE"
git -C "$dir" -c advice.detachedHead=false checkout -q "$LINE"
echo "beeper-line $(git -C "$dir" rev-parse HEAD)"
# Google Chat is a main-commit pin (deps.lock "branch_pin"), not part of the release set.
GOOGLECHAT=$(sed -n 's#^github.com/Deniel9204/mautrix-googlechat  *[^ ]*  *\([0-9a-f]\{40\}\) .*#\1#p' "$ROOT/deps.lock")
dir="$ROOT/third_party/mautrix-googlechat"
[ -d "$dir" ] || git clone -q "https://github.com/Deniel9204/mautrix-googlechat" "$dir"
git -C "$dir" fetch -q origin main
git -C "$dir" -c advice.detachedHead=false checkout -q "$GOOGLECHAT"
echo "mautrix-googlechat $(git -C "$dir" rev-parse HEAD)"
