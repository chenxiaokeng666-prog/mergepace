#!/usr/bin/env bash
# trim-go-cache.sh DIR [MAX_GB]: keep a self-hosted runner's Go build cache under MAX_GB
# (default 30). Run it at the start of a job, before anything uses the cache: each runner
# has its own cache, so nothing reads it while it shrinks. Go marks an entry it uses by its
# modification time, so entries unused longest go first (7, 3, then 1 day or more). Entries
# used in the last day always stay: a busy runner's day is about 26 GB, and emptying the
# cache made every job rebuild everything while its tests ran (2026-12-15).
#
# Why (2026-12-14): the runners' caches grew to 30–50 GB each and never shrank; the shared
# disk reached 92%, and a cache cleaned by hand while a job ran failed main.
set -euo pipefail
dir="${1:?usage: trim-go-cache.sh DIR [MAX_GB]}"
max="${2:-30}"
[[ -d "$dir" ]] || exit 0
size() { du -s --block-size=1G "$dir" | cut -f1; }
gb="$(size)"
((gb > max)) || { echo "Go cache $dir: ${gb} GB (limit ${max} GB)"; exit 0; }
for days in 7 3 1; do
  find "$dir" -type f -mtime +"$((days - 1))" -delete 2>/dev/null || true
  now="$(size)"
  echo "Go cache $dir: ${gb} GB -> ${now} GB (entries unused ${days}+ days removed)"
  ((now > max)) || exit 0
done
echo "Go cache $dir: still ${now} GB, all used in the last day: kept"
