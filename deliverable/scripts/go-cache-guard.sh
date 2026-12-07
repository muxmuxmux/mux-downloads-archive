#!/bin/sh
# Warn before a build when the Go build cache is large. go-build is fully regenerable but grows
# without bound across many worktrees, and a full cache can fill the shared volume mid-build.
# MUX_GO_CACHE_WARN_GIB overrides the 20 GiB threshold. This only warns; it never deletes.
limit_gib=${MUX_GO_CACHE_WARN_GIB:-20}
cache=$(go env GOCACHE 2>/dev/null) || exit 0
[ -n "$cache" ] && [ -d "$cache" ] || exit 0
used_kib=$(du -sk "$cache" 2>/dev/null | cut -f1)
[ -n "$used_kib" ] || exit 0
used_gib=$((used_kib / 1048576))
if [ "$used_gib" -ge "$limit_gib" ]; then
    echo "warning: Go build cache $cache is ${used_gib} GiB (limit ${limit_gib} GiB)." >&2
    echo "warning: trim it with 'go clean -cache' (regenerable) before builds fill the disk." >&2
fi
exit 0
