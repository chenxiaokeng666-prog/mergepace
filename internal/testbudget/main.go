// Command testbudget keeps the tests fast: it reads `go test -json` on
// stdin, prints the usual test output, and fails when a top-level test took
// longer than its budget. CI runs it on pull requests, so a slow new test is
// caught before it lands, not after it makes main's run too long.
//
//	go test -json ./... | go run ./internal/testbudget -limit 20s -allow sim.TestNoisyShort=60s
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

type event struct {
	Action  string
	Package string
	Test    string
	Elapsed float64
	Output  string
}

// allowList is -allow pkg.Test=duration, repeatable.
type allowList map[string]time.Duration

func (a allowList) String() string { return fmt.Sprint(map[string]time.Duration(a)) }

func (a allowList) Set(v string) error {
	name, d, ok := strings.Cut(v, "=")
	if !ok {
		return fmt.Errorf("want pkg.Test=duration, got %q", v)
	}
	dur, err := time.ParseDuration(d)
	if err != nil {
		return err
	}
	a[name] = dur
	return nil
}

func main() {
	limit := flag.Duration("limit", 20*time.Second, "most time one top-level test may take")
	allow := allowList{}
	flag.Var(allow, "allow", "a larger budget for one test: pkg.Test=duration (pkg is the last path element)")
	flag.Parse()
	os.Exit(run(os.Stdin, os.Stdout, *limit, allow))
}

// run returns 1 when a test failed or went over its budget.
func run(in io.Reader, out io.Writer, limit time.Duration, allow allowList) int {
	failed := false
	// Each package's tests over their budget, and the packages whose results
	// came from Go's test cache: a cached package replays the elapsed time of
	// the run that was cached, so a test once slowed by a busy runner would
	// fail every re-run of the same commit (#6626, 2026-12-15). Those times
	// were already judged when they ran.
	over := map[string][]string{}
	cached := map[string]bool{}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		line := sc.Bytes()
		var e event
		if len(line) == 0 || line[0] != '{' || json.Unmarshal(line, &e) != nil {
			fmt.Fprintf(out, "%s\n", line) // build errors and other plain lines
			continue
		}
		if e.Output != "" {
			fmt.Fprint(out, e.Output)
			if e.Test == "" && strings.Contains(e.Output, "(cached)") {
				cached[e.Package] = true
			}
		}
		switch e.Action {
		case "fail":
			failed = true
		case "pass":
			if e.Test == "" || strings.Contains(e.Test, "/") {
				continue
			}
			name := path.Base(e.Package) + "." + e.Test
			budget := limit
			if b, ok := allow[name]; ok {
				budget = b
			}
			took := time.Duration(e.Elapsed * float64(time.Second))
			if took > budget {
				over[e.Package] = append(over[e.Package], fmt.Sprintf("  %s took %s (budget %s)", name, took.Round(100*time.Millisecond), budget))
			}
		}
	}
	if err := sc.Err(); err != nil {
		fmt.Fprintf(out, "testbudget: couldn't read the test output: %v\n", err)
		return 1
	}
	var lines []string
	for pkg, l := range over {
		if !cached[pkg] {
			lines = append(lines, l...)
		}
	}
	if len(lines) > 0 {
		sort.Strings(lines)
		fmt.Fprintf(out, "\nThese tests took longer than their budget:\n%s\n"+
			"Make them faster (fewer cases, t.Parallel, no real sleeps), or if the time is needed,\n"+
			"give the test its own -allow budget in .github/workflows/ci.yml and say why there.\n", strings.Join(lines, "\n"))
		return 1
	}
	if failed {
		return 1
	}
	return 0
}
