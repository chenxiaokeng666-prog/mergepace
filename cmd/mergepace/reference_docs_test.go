package main

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The command line reference (docs/guide/reference/command-line.md) is
// checked against the code, so it can't drift: a command or a flag that
// exists in code but not on the page fails here, and so does a page that
// documents a command or flag the code doesn't have.

// internalCommands are started by Mergepace itself, not typed by people.
var internalCommands = map[string]bool{"agent-run": true, "agent-check": true, "git-credential": true}

// commandNames reads the names in main's command switch.
func commandNames(t *testing.T) []string {
	t.Helper()
	src := readSource(t, "main.go")
	re := regexp.MustCompile(`(?m)^\s*case ((?:"[a-z-]+",?\s*)+):`)
	quoted := regexp.MustCompile(`"([a-z-]+)"`)
	seen := map[string]bool{}
	var out []string
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		for _, q := range quoted.FindAllStringSubmatch(m[1], -1) {
			n := q[1]
			if strings.HasPrefix(n, "-") || n == "help" || internalCommands[n] || seen[n] {
				continue
			}
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// flagNames reads every flag a command declares. work_agentuser.go holds
// the internal agent-run and agent-check commands' flags, so it is left out.
func flagNames(t *testing.T) map[string]bool {
	t.Helper()
	re := regexp.MustCompile(`\.(?:String|Bool|Int|Float64|Duration|Func)\("([a-z][a-z0-9-]*)"`)
	out := map[string]bool{}
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		n := f.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") || n == "work_agentuser.go" {
			continue
		}
		for _, m := range re.FindAllStringSubmatch(readSource(t, n), -1) {
			out[m[1]] = true
		}
	}
	return out
}

func readSource(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestReferenceCommandsAndFlags(t *testing.T) {
	page := readSource(t, "../../docs/guide/reference/command-line.md")

	cmds := commandNames(t)
	if len(cmds) < 15 {
		t.Fatalf("found only %d commands; the switch reader is broken", len(cmds))
	}
	known := map[string]bool{}
	for _, c := range cmds {
		known[c] = true
		if !regexp.MustCompile("mergepace " + regexp.QuoteMeta(c) + `\b`).MatchString(page) {
			t.Errorf("command line page doesn't document `mergepace %s`", c)
		}
	}

	flags := flagNames(t)
	if len(flags) < 40 {
		t.Fatalf("found only %d flags; the flag reader is broken", len(flags))
	}
	for f := range flags {
		if !regexp.MustCompile(`--` + regexp.QuoteMeta(f) + `\b`).MatchString(page) {
			t.Errorf("command line page doesn't document --%s", f)
		}
	}
	// Every flag the page names is one the code has.
	flagToken := regexp.MustCompile("(?:^|[\\s`])--([a-z][a-z0-9-]*)")
	for _, m := range flagToken.FindAllStringSubmatch(page, -1) {
		if !flags[m[1]] {
			t.Errorf("command line page documents --%s, which no command has", m[1])
		}
	}
}
