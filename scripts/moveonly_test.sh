#!/usr/bin/env bash
# Tests scripts/moveonly.sh (#6583) in a throwaway git repository:
#
#   - a clean split passes;
#   - a dropped comment line, a doubled comment line, a rewritten test body,
#     a new helper and a file outside the list each fail and name the line
#     or the file.
#
# Usage: scripts/moveonly_test.sh
set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/moveonly.sh"
repo=$(mktemp -d)
trap 'rm -rf "$repo"' EXIT
cd "$repo"

git init -q -b main
git config user.email test@example.com
git config user.name test
git config commit.gpgsign false

cat >big_test.go <<'GO'
package big

import (
	"fmt"
	"testing"
)

// TestOne checks one.
func TestOne(t *testing.T) {
	// the first step
	if got := fmt.Sprint(1); got != "1" {
		t.Fatal(got)
	}
}

// TestTwo checks two.
func TestTwo(t *testing.T) {
	// the second step
	if got := fmt.Sprint(2); got != "2" {
		t.Fatal(got)
	}
}
GO
echo "other" >other.txt
git add -A
git commit -q -m base

# fresh: back to the base, then write the split: the first test stays in
# big_test.go, the second moves to two_test.go.
fresh() {
	git reset -q --hard main
	git clean -fdq
	cat >big_test.go <<'GO'
package big

import (
	"fmt"
	"testing"
)

// TestOne checks one.
func TestOne(t *testing.T) {
	// the first step
	if got := fmt.Sprint(1); got != "1" {
		t.Fatal(got)
	}
}
GO
	cat >two_test.go <<'GO'
package big

import (
	"fmt"
	"testing"
)

// TestTwo checks two.
func TestTwo(t *testing.T) {
	// the second step
	if got := fmt.Sprint(2); got != "2" {
		t.Fatal(got)
	}
}
GO
}

fail=0
out=$(mktemp)

# expect NAME WANT [TEXT]: runs the script on the current tree; WANT is pass or
# fail; with fail, the output must contain TEXT.
expect() {
	local name=$1 want=$2 text=${3:-} code=0
	"$script" main big_test.go -- big_test.go two_test.go >"$out" 2>&1 || code=$?
	if [ "$want" = pass ] && [ "$code" -eq 0 ]; then
		echo "ok   $name"
	elif [ "$want" = fail ] && [ "$code" -eq 1 ] && grep -qF -- "$text" "$out"; then
		echo "ok   $name"
	else
		echo "FAIL $name (want $want, exit $code)"
		sed 's/^/     /' "$out"
		fail=1
	fi
}

fresh
expect "clean split" pass "no lines added or lost"

fresh
grep -v 'the second step' two_test.go >x && mv x two_test.go
expect "dropped comment line" fail "- // the second step"

fresh
sed -i 's|^\t// the second step|\t// the second step\n\t// the second step|' two_test.go
expect "doubled comment line" fail "+ // the second step"

fresh
sed -i 's|got != "2"|got != "two"|' two_test.go
expect "rewritten test body" fail 'if got := fmt.Sprint(2); got != "2" {'

fresh
printf '\nfunc helper() int { return 1 }\n' >>two_test.go
expect "new helper" fail "+ func helper() int { return 1 }"

fresh
echo changed >other.txt
expect "file outside the list" fail "other.txt"

fresh
echo extra >extra.txt
expect "new file outside the list" fail "extra.txt"

fresh
code=0
"$script" nosuchref big_test.go -- two_test.go >"$out" 2>&1 || code=$?
if [ "$code" -eq 2 ]; then echo "ok   unknown base"; else echo "FAIL unknown base (exit $code)"; fail=1; fi

exit "$fail"
