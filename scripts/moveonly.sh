#!/usr/bin/env bash
# Move-only check (#6583): for a task whose Done when says "only moves" (a file
# split), lists every line the pull request added or lost, comment lines
# included, and every changed file outside the files named. Exits 1 if there
# is anything to list.
#
# Usage: scripts/moveonly.sh <base> <old files...> -- <new files...>
#   <base>       the commit the work started from, e.g. origin/main
#   <old files>  the files the code moves out of (read at <base>)
#   <new files>  the files the code moves into (read as they are now; an old
#                file that stays and shrinks is named in both lists)
#
# Compared: every line of the old files against every line of the new files,
# as a count per line (so a doubled line counts). Left out: blank lines,
# leading and trailing spaces, and in Go files the `package` line and the
# `import` lines, since a split changes those.
set -euo pipefail

usage() {
	echo "Usage: scripts/moveonly.sh <base> <old files...> -- <new files...>" >&2
	exit 2
}

[ "$#" -ge 4 ] || usage
base=$1
shift
old=()
new=()
seen_sep=0
for arg in "$@"; do
	if [ "$arg" = "--" ]; then
		[ "$seen_sep" -eq 0 ] || usage
		seen_sep=1
	elif [ "$seen_sep" -eq 0 ]; then
		old+=("$arg")
	else
		new+=("$arg")
	fi
done
{ [ "$seen_sep" -eq 1 ] && [ "${#old[@]}" -gt 0 ] && [ "${#new[@]}" -gt 0 ]; } || usage

cd "$(git rev-parse --show-toplevel)"
git rev-parse --verify -q "$base^{commit}" >/dev/null || {
	echo "moveonly: can't find $base. Pass the commit your work started from, e.g. origin/main." >&2
	exit 2
}

# lines FILE: the file's lines that count, one per line, trimmed. Reads stdin.
lines() {
	case $1 in
	*.go)
		awk '
			/^[ \t]*$/ { next }
			inimp { if ($0 ~ /^[ \t]*\)[ \t]*$/) inimp = 0; next }
			/^package[ \t]/ { next }
			/^import[ \t]*\(/ { inimp = 1; next }
			/^import[ \t]/ { next }
			{ gsub(/^[ \t]+|[ \t]+$/, ""); print }'
		;;
	*)
		awk '/^[ \t]*$/ { next } { gsub(/^[ \t]+|[ \t]+$/, ""); print }'
		;;
	esac
}

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

: >"$work/old.txt"
for f in "${old[@]}"; do
	if ! git cat-file -e "$base:$f" 2>/dev/null; then
		echo "moveonly: $f isn't in $base. List only files that exist there." >&2
		exit 2
	fi
	git show "$base:$f" | lines "$f" >>"$work/old.txt"
done
: >"$work/new.txt"
for f in "${new[@]}"; do
	if [ ! -f "$f" ]; then
		# An old file that was removed has nothing left to compare.
		case " ${old[*]} " in *" $f "*) continue ;; esac
		echo "moveonly: $f doesn't exist. List only files the pull request creates or keeps." >&2
		exit 2
	fi
	lines "$f" <"$f" >>"$work/new.txt"
done

export LC_ALL=C
sort "$work/old.txt" >"$work/old.sorted"
sort "$work/new.txt" >"$work/new.sorted"
comm -23 "$work/old.sorted" "$work/new.sorted" >"$work/lost.txt"
comm -13 "$work/old.sorted" "$work/new.sorted" >"$work/added.txt"

# Every file the work changed (committed, staged, edited or new) that isn't named.
{
	git diff --name-only "$base" --
	git ls-files --others --exclude-standard
} | sort -u >"$work/changed.txt"
printf '%s\n' "${old[@]}" "${new[@]}" | sort -u >"$work/named.txt"
comm -23 "$work/changed.txt" "$work/named.txt" >"$work/outside.txt"

bad=0
if [ -s "$work/lost.txt" ]; then
	bad=1
	echo "Lines lost (in the old files, not in the new ones):"
	sed 's/^/  - /' "$work/lost.txt"
fi
if [ -s "$work/added.txt" ]; then
	bad=1
	echo "Lines added (in the new files, not in the old ones):"
	sed 's/^/  + /' "$work/added.txt"
fi
if [ -s "$work/outside.txt" ]; then
	bad=1
	echo "Files changed that aren't in either list:"
	sed 's/^/  /' "$work/outside.txt"
fi
if [ "$bad" -eq 1 ]; then
	echo "moveonly: not only moves. Put these back, or take them out of this pull request."
	exit 1
fi
echo "moveonly: no lines added or lost ($(wc -l <"$work/old.txt" | tr -d ' ') lines in ${#old[@]} old file(s), moved into ${#new[@]} new file(s)); no other file changed."
