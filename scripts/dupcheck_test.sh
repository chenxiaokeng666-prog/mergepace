#!/usr/bin/env bash
# Tests scripts/dupcheck.sh (#6341): builds a throwaway git repository and
# checks that only copies a branch adds are reported.
#
#   - adding a copy of an existing function fails and names both places;
#   - moving existing code to a new file passes;
#   - editing a file that already held copies passes.
#
# Usage: scripts/dupcheck_test.sh   (needs go, or dupl on PATH)
set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/dupcheck.sh"
repo=$(mktemp -d)
trap 'rm -rf "$repo"' EXIT
cd "$repo"

git init -q -b main
git config user.email test@example.com
git config user.name test
git config commit.gpgsign false

# fn NAME: a Go function well over 50 tokens; every NAME has the same body,
# so two of them are a clone group.
fn() {
	cat <<EOF
func $1(items []string, limit int) (map[string]int, error) {
	counts := make(map[string]int, len(items))
	for i, item := range items {
		if i >= limit {
			return nil, fmt.Errorf("too many items: %d over %d", len(items), limit)
		}
		if item == "" {
			continue
		}
		counts[item] = counts[item] + i + 1
	}
	if len(counts) == 0 {
		return nil, fmt.Errorf("no items in %v", items)
	}
	return counts, nil
}
EOF
}

# The base: a.go already holds two copies (old copies, not any branch's).
{
	printf 'package demo\n\nimport "fmt"\n\n'
	fn oldOne
	echo
	fn oldTwo
	printf '\nfunc small() int { return 1 }\n'
} > a.go
git add a.go
git commit -q -m base

fails=0
# expect NAME WANT_EXIT [TEXT...]: runs the check on the current branch.
expect() {
	local name=$1 want=$2 out got
	shift 2
	set +e
	out=$(DUPCHECK_BASE=main bash "$script" 2>&1)
	got=$?
	set -e
	if [ "$got" -ne "$want" ]; then
		echo "FAIL $name: exit $got, want $want"
		echo "$out" | sed 's/^/    /'
		fails=$((fails + 1))
		return
	fi
	for text in "$@"; do
		if ! grep -qF -- "$text" <<<"$out"; then
			echo "FAIL $name: output doesn't name $text"
			echo "$out" | sed 's/^/    /'
			fails=$((fails + 1))
			return
		fi
	done
	echo "ok   $name (exit $got)"
}

# A new copy of old code: fails and names both places.
git checkout -q -b add-copy main
{
	printf 'package demo\n\nimport "fmt"\n\n'
	fn newCopy
} > b.go
git add b.go
git commit -q -m "add a copy"
expect "new copy fails" 1 "New copied code" "a.go:" "b.go:"

# A pure move: oldTwo goes to its own file, the number of copies stays two.
git checkout -q -b move main
{
	printf 'package demo\n\nimport "fmt"\n\n'
	fn oldOne
	printf '\nfunc small() int { return 1 }\n'
} > a.go
{
	printf 'package demo\n\nimport "fmt"\n\n'
	fn oldTwo
} > c.go
git add a.go c.go
git commit -q -m "move oldTwo"
expect "move passes" 0 "no new copied code"

# An edit to a file that already held copies.
git checkout -q -b edit main
sed -i 's/return 1 }/return 2 }/' a.go
git commit -q -am "edit a.go"
expect "edit of a file with old copies passes" 0 "no new copied code"

if [ "$fails" -gt 0 ]; then
	echo "dupcheck_test: $fails failed"
	exit 1
fi
echo "dupcheck_test: all passed"
