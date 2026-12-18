#!/usr/bin/env bash
# Fails when a pull request adds code copied from elsewhere in the repository:
# a clone of 50 tokens or more (dupl -t 50), with every place named (#4157).
#
# Only new copies count (owner, 2026-12-11). A clone group is reported when it
# has a place in a changed file and the code of one of its places appears more
# often in the repository than it did on the base. Copies that were already on
# the base aren't the pull request's: moving them to another file (a split) or
# editing a file that holds them is not reported.
#
# Usage: scripts/dupcheck.sh            (compares with origin/main)
#        DUPCHECK_BASE=<ref> scripts/dupcheck.sh
set -euo pipefail

DUPL_VERSION=v1.1.0
BASE=${DUPCHECK_BASE:-origin/main}
cd "$(git rev-parse --show-toplevel)"

mapfile -t changed < <(git diff --name-only --diff-filter=ACMR "$BASE"...HEAD -- '*.go')
if [ "${#changed[@]}" -eq 0 ]; then
	echo "dupcheck: no Go files changed against $BASE"
	exit 0
fi

dupl_bin=$(command -v dupl || true)
if [ -z "$dupl_bin" ]; then
	echo "dupcheck: installing dupl $DUPL_VERSION"
	go install "github.com/mibk/dupl@$DUPL_VERSION"
	dupl_bin="$(go env GOPATH)/bin/dupl"
fi

work=$(mktemp -d)
basetree="$work/base"
trap 'git worktree remove --force "$basetree" >/dev/null 2>&1 || true; rm -rf "$work"' EXIT
git worktree add -q --detach "$basetree" "$(git merge-base "$BASE" HEAD)"

mapfile -t files < <(git ls-files -- '*.go')
{ echo "#"; printf '%s\n' "${changed[@]}"; } > "$work/changed.txt"

# The clone groups with a place in a changed file, one line per place:
#   group <TAB> file:start,end <TAB> the place's code (lines trimmed, joined)
"$dupl_bin" -t 50 "${files[@]}" | awk -F'\t' '
	FILENAME == ARGV[1] { if (FNR > 1) ch[$0] = 1; next }
	/^found [0-9]+ clones:/ { flush(); next }
	/^  .+:[0-9]+,[0-9]+$/ { mem[++cnt] = substr($0, 3); next }
	END { flush() }
	function flush(   i, f, hit, r, se, key, n, line) {
		hit = 0
		for (i = 1; i <= cnt; i++) { f = mem[i]; sub(/:[0-9]+,[0-9]+$/, "", f); if (f in ch) hit = 1 }
		if (hit) {
			g++
			for (i = 1; i <= cnt; i++) {
				f = mem[i]; sub(/:[0-9]+,[0-9]+$/, "", f)
				r = mem[i]; sub(/^.*:/, "", r); split(r, se, ",")
				key = ""; n = 0
				while ((getline line < f) > 0) {
					n++
					if (n > se[2]) break
					if (n >= se[1]) { gsub(/\t/, " ", line); gsub(/^ +| +$/, "", line); key = key line "\034" }
				}
				close(f)
				print g "\t" mem[i] "\t" key
			}
		}
		cnt = 0
	}
' "$work/changed.txt" - > "$work/groups.txt"

if [ ! -s "$work/groups.txt" ]; then
	echo "dupcheck: no new copied code in ${#changed[@]} changed Go file(s)"
	exit 0
fi

# count DIR: how often each place's code appears in DIR's Go files.
count() {
	local dir=$1
	git -C "$dir" ls-files -- '*.go' | sed "s|^|$dir/|" | awk -F'\t' '
		FNR == NR { keys[$3] = 0; next }
		{
			text = ""
			while ((getline line < $0) > 0) { gsub(/\t/, " ", line); gsub(/^ +| +$/, "", line); text = text line "\034" }
			close($0)
			for (k in keys) {
				rest = text
				while ((i = index(rest, k)) > 0) { keys[k]++; rest = substr(rest, i + length(k)) }
			}
		}
		END { for (k in keys) print keys[k] "\t" k }
	' "$work/groups.txt" -
}
count "$basetree" > "$work/base.txt"
count . > "$work/head.txt"

if ! awk -F'\t' '
	FILENAME == ARGV[1] { base[$2] = $1; next }
	FILENAME == ARGV[2] { head[$2] = $1; next }
	{
		if (head[$3] > base[$3]) fresh[$1] = 1
		if (!($1 in places)) order[++n] = $1
		places[$1] = places[$1] "  " $2 "\n"
	}
	END {
		for (i = 1; i <= n; i++) if (fresh[order[i]]) { printf "New copied code (50 tokens or more):\n%s\n", places[order[i]]; bad++ }
		exit (bad > 0)
	}
' "$work/base.txt" "$work/head.txt" "$work/groups.txt"; then
	echo "Move the shared code into one function or package and call it from both places, then run this check again."
	exit 1
fi
echo "dupcheck: no new copied code in ${#changed[@]} changed Go file(s)"
