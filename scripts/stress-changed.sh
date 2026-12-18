#!/usr/bin/env bash
# stress-changed.sh: run each Go test a pull request adds or changes 5 times
# under -race, so a flaky test fails its own pull request instead of main
# (owner, 2026-12-14: three flaky tests reached main that day).
#
# A test counts as changed when a line inside its func (a top-level
# `func TestX(`) is added or changed against the base. Helpers it calls are
# not followed: main's full run stays the backstop.
#
#   scripts/stress-changed.sh            # against STRESS_BASE (default origin/main)
#   STRESS_COUNT=20 scripts/stress-changed.sh
#
# (5 runs: owner, 2026-12-14, #6508.) Env: STRESS_BASE (the commit to compare with; CI passes HEAD^1, the pull
# request's base in its merge commit), STRESS_COUNT (5), STRESS_MAX_TESTS
# (40: past that, the first 40 run and the rest are named), STRESS_TIMEOUT
# (10m per package).
set -euo pipefail

base="${STRESS_BASE:-origin/main}"
count="${STRESS_COUNT:-5}"
max="${STRESS_MAX_TESTS:-40}"
timeout="${STRESS_TIMEOUT:-10m}"

# changed_tests FILE: the names of the top-level Test funcs that hold an
# added or changed line of FILE against base.
changed_tests() {
  local f="$1" lines
  lines="$(git diff -U0 "$base" -- "$f" | awk '
    /^@@/ {
      split($3, a, ","); start = substr(a[1], 2) + 0; n = (a[2] == "" ? 1 : a[2] + 0)
      for (i = 0; i < n; i++) print start + i
    }')"
  [ -n "$lines" ] || return 0
  awk -v want="$lines" '
    BEGIN { m = split(want, w, "\n"); for (i = 1; i <= m; i++) hit[w[i]] = 1 }
    /^func Test[A-Za-z0-9_]*\(/ { name = $2; sub(/\(.*/, "", name); cur = name; next }
    /^func / { cur = "" }
    /^}/ { if (cur != "" && hit[NR]) seen[cur] = 1; cur = "" ; next }
    { if (cur != "" && hit[NR]) seen[cur] = 1 }
    END { for (t in seen) print t }
  ' "$f"
}

declare -A by_pkg=()
total=0
skipped=()
while IFS= read -r f; do
  [ -f "$f" ] || continue
  while IFS= read -r t; do
    [ -n "$t" ] || continue
    if ((total >= max)); then skipped+=("$t"); continue; fi
    dir="./$(dirname "$f")"
    by_pkg["$dir"]="${by_pkg[$dir]:+${by_pkg[$dir]}|}$t"
    total=$((total + 1))
  done < <(changed_tests "$f" | sort)
done < <(git diff --name-only --diff-filter=AM "$base" -- '*_test.go' | sort)

if ((total == 0)); then
  echo "stress-changed: no added or changed Go tests against $base."
  exit 0
fi
echo "stress-changed: $total test(s) changed against $base; each runs $count times under -race."
((${#skipped[@]} == 0)) || echo "stress-changed: past $max tests, not stressed here: ${skipped[*]}"

failed=0
for dir in $(printf '%s\n' "${!by_pkg[@]}" | sort); do
  names="${by_pkg[$dir]}"
  echo "=== $dir: ${names//|/, }"
  if ! GOMAXPROCS=2 go test -race -shuffle=on -count="$count" -timeout "$timeout" -run "^(${names})\$" "$dir"; then
    failed=1
    echo "::error::A changed test in $dir failed under $count runs: fix why it isn't reliable (docs: AGENTS.md, flaky tests), don't add retries."
  fi
done
exit "$failed"
