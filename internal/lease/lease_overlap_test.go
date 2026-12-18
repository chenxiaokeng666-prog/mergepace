package lease

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/match"
)

func TestOverlap(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"api/openapi.yaml", "api/openapi.yaml", true},
		{"api/openapi.yaml", "api/other.yaml", false},
		{"api/**", "api/openapi.yaml", true},
		{"web/**", "api/openapi.yaml", false},
		{"api/**", "api/v1/**", true},
		{"api/v1/**", "api/v2/**", false},
		{"**/*.gen.ts", "packages/x/schema.gen.ts", true},
		{"**/*.gen.ts", "web/**", true}, // both globs, root prefix: be safe
		{"backend/*.go", "backend/server.go", true},
		{"backend/users", "backend/users/x.go", true}, // a plain folder covers its files
		{"backend/users/", "backend/users/x.go", true},
		{"backend/users", "backend/users-old/x.go", false},
		{"backend/users", "backend/users/*.go", true},
		{"web", "api/**", false},
		{"docs", "**/*.md", true},
		{"web/src", "web/*/app.ts", true},
		{"web/src/", "web/*/app.ts", true},
		{"web/lib", "web/src/**", false},
		{"api/x.go", "**/*.md", false},
		{"README.md", "**/*.md", true},
		// Two globs in the same plain folder without "**" (#2644): exact.
		{"docs/guide/whats-new/????-??-??-281-*.md", "docs/guide/whats-new/????-??-??-2637-*.md", false},
		{"docs/guide/whats-new/????-??-??-28-*.md", "docs/guide/whats-new/????-??-??-281-*.md", false},
		{"docs/guide/whats-new/*-281-*.md", "docs/guide/whats-new/*-2637-*.md", true}, // 2026-11-17-281-2637-x.md
		{"docs/guide/whats-new/????-??-??-281-*.md", "docs/guide/whats-new/*-281-*.md", true},
		{"docs/guide/whats-new/????-??-??-281-*.md", "docs/guide/whats-new/????-??-??-281-*.md", true},
		{"docs/*.md", "docs/a*.md", true},
		{"docs/*.md", "docs/*.go", false},
		{"*.go", "*.md", false},
		{"docs/a?", "docs/b*", false},
		{"docs/[ab]*", "docs/[^a-b]*", false},
		{"docs/[ab]*", "docs/[^a]*", true},
		{`docs/\*`, "docs/a*", false},
		{`docs/\*`, "docs/?", true},
		// Everything else keeps its answer: "**", different folders, a
		// wildcard in the folder, a glob path.Match can't read.
		{"docs/**/*.md", "docs/*.go", true},
		{"docs/*.md", "docs/x/*.go", true},
		{"docs/*.md", "web/*.md", false},
		{"docs/*/a.md", "docs/*/b.md", true},
		{"docs/[a-", "docs/b*", true},
		{"docs/[]a]", "docs/b*", true},
		{"docs/a*\\", "docs/b*", true},
		// A Go file covers its own test file (#1149), only its own.
		{"a/x.go", "a/x_test.go", true},
		{"a/x.go", "a/*_test.go", true},
		{"a/x.go", "a/x_*.go", true},
		{"a/x.go", "a/y_test.go", false},
		{"a/x.go", "b/x_test.go", false},
		{"a/x.go", "a/*.md", false},
		{"a/x_test.go", "a/x_test_test.go", false},
		{"a/x.go", "a/y.go", false},
		{"a/x.ts", "a/x_test.ts", false},
		{"a/x.go", "a/x.go_test.go", false},
		{"a/x.go", "a/y.go/x_test.go", false},
	}
	for _, c := range cases {
		if got := Overlap(c.a, c.b); got != c.want {
			t.Errorf("Overlap(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
		if got := Overlap(c.b, c.a); got != c.want {
			t.Errorf("Overlap(%q, %q) = %v, want %v (reversed)", c.b, c.a, got, c.want)
		}
	}
}

// TestOverlapSameFolderGenerated checks the exact answer for two globs in
// one folder against match.Glob: every overlap comes with a name both
// match, and when there is none, no name up to the longest that could
// match both does. The names use a letter from each stretch the globs'
// sets tell apart.
func TestOverlapSameFolderGenerated(t *testing.T) {
	t.Parallel()
	atoms := []string{"a", "b", "1", "-", "?", "*", "[ab]", "[^a]", "[0-9]", "[a-b1]", `\-`}
	letters := []rune("ab1-.x")
	rng := rand.New(rand.NewPCG(2644, 1))
	glob := func() (string, int) {
		n := 1 + rng.IntN(3)
		var b strings.Builder
		runes := 0
		for range n {
			a := atoms[rng.IntN(len(atoms))]
			b.WriteString(a)
			if a != "*" {
				runes++
			}
		}
		return b.String(), n
	}
	// names calls f with every name of up to n letters.
	var names func(prefix []rune, n int, f func(string) bool) bool
	names = func(prefix []rune, n int, f func(string) bool) bool {
		if f(string(prefix)) {
			return true
		}
		if n == 0 {
			return false
		}
		for _, l := range letters {
			if names(append(prefix, l), n-1, f) {
				return true
			}
		}
		return false
	}
	seenFalse := 0
	for range 400 {
		ga, na := glob()
		gb, nb := glob()
		a, b := "dir/"+ga, "dir/"+gb
		if !hasWild(a) || !hasWild(b) || strings.Contains(a+" "+b, "**") {
			continue // a plain path or "**", decided as before
		}
		name, overlap, ok := sameFolderNames(a, b)
		if !ok {
			t.Fatalf("sameFolderNames(%q, %q) didn't decide", a, b)
		}
		if got := Overlap(a, b); got != overlap || Overlap(b, a) != overlap {
			t.Fatalf("Overlap(%q, %q) = %v, sameFolderNames says %v", a, b, got, overlap)
		}
		if overlap {
			if !match.Glob(a, "dir/"+name) || !match.Glob(b, "dir/"+name) {
				t.Fatalf("%q and %q overlap on %q, but match.Glob doesn't match both", a, b, name)
			}
			continue
		}
		seenFalse++
		// Each step of a common name takes a token of one glob or both,
		// so the shortest is at most na+nb runes.
		names(nil, na+nb, func(n string) bool {
			if match.Glob(a, "dir/"+n) && match.Glob(b, "dir/"+n) {
				t.Fatalf("Overlap(%q, %q) = false, but %q matches both", a, b, n)
			}
			return false
		})
	}
	if seenFalse == 0 {
		t.Fatal("no generated pair was apart: the test checks nothing on that side")
	}
}

// A claim on a Go file clashes with a claim on its test file, through
// OverlapAny as claims and open pull request holds check (#1149), but the
// paths the claim stores stay as asked: the merge rules read them.
func TestTestFileClaimsClash(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	s, err := Open("")
	if err != nil {
		t.Fatal(err)
	}
	refuse := func(paths []string) func([]Lease) error {
		return func(active []Lease) error {
			for _, o := range active {
				if hits := OverlapAny(paths, o.Paths); len(hits) > 0 {
					return errors.New("clash with " + o.Task + ": " + strings.Join(hits, ", "))
				}
			}
			return nil
		}
	}
	grant := func(agent, task string, paths ...string) (Lease, error) {
		return s.GrantChecked("acme/app", agent, "", task, paths, time.Hour, now, refuse(paths))
	}
	first, err := grant("b1", "#1", "a/x.go")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a/x.go"}; !reflect.DeepEqual(first.Paths, want) {
		t.Errorf("granted paths %v, want %v", first.Paths, want)
	}
	if got, ok := s.Get(first.ID, now); !ok || !reflect.DeepEqual(got.Paths, []string{"a/x.go"}) {
		t.Errorf("stored paths %v (found %v), want only a/x.go", got.Paths, ok)
	}
	for _, p := range []string{"a/x_test.go", "a/*_test.go"} {
		if _, err := grant("b2", "#2", p); err == nil {
			t.Errorf("a claim on %s was granted beside one on a/x.go", p)
		}
	}
	if _, err := grant("b3", "#3", "a/y_test.go"); err != nil {
		t.Errorf("a/y_test.go: %v", err)
	}
	// The other way round: a test file held first keeps its source file's
	// claim off.
	if _, err := grant("b4", "#4", "a/y.go"); err == nil {
		t.Error("a claim on a/y.go was granted beside one on a/y_test.go")
	}
}
