package match

import (
	"strconv"
	"sync"
	"testing"
)

// Glob keeps compiled patterns, gives the same answers as a fresh compile,
// and keeps at most globKeepMost of them, even from many goroutines.
func TestGlobKeepsCompiledPatterns(t *testing.T) {
	t.Parallel()
	cases := []struct {
		pat, p string
		want   bool
	}{
		{"internal/**/*.go", "internal/web/x.go", true},
		{"internal/**/*.go", "cmd/x.go", false},
		{"**/docs/**/*.py", "a/docs/b/c.py", true},
		{"deploy/**", "deploy/cloudrun/setup.sh", true},
	}
	for range 3 { // the second and third time from what's kept
		for _, c := range cases {
			if got := Glob(c.pat, c.p); got != c.want || got != Compile(c.pat).Match(c.p) {
				t.Fatalf("Glob(%q, %q) = %v, want %v", c.pat, c.p, got, c.want)
			}
		}
	}
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range globKeepMost {
				pat := "g" + strconv.Itoa(g) + "/" + strconv.Itoa(i) + "/**"
				if !Glob(pat, pat[:len(pat)-2]+"x") {
					t.Errorf("no match for %q", pat)
					return
				}
			}
		}()
	}
	wg.Wait()
	globKept.mu.RLock()
	n := len(globKept.m)
	globKept.mu.RUnlock()
	if n > globKeepMost {
		t.Fatalf("%d patterns kept, over %d", n, globKeepMost)
	}
	long := string(make([]byte, globKeepLongest+1))
	if Glob(long, "x") {
		t.Fatal("long pattern matched")
	}
	globKept.mu.RLock()
	_, kept := globKept.m[long]
	globKept.mu.RUnlock()
	if kept {
		t.Fatal("a pattern over globKeepLongest was kept")
	}
}

// From what's kept, Glob doesn't allocate.
// Not parallel: AllocsPerRun refuses to run in a parallel test.
func TestKeptGlobDoesNotAllocate(t *testing.T) {
	Glob("internal/**/*.go", "internal/web/x.go")
	if n := testing.AllocsPerRun(100, func() { Glob("internal/**/*.go", "internal/web/x.go") }); n != 0 {
		t.Fatalf("%v allocations per Glob", n)
	}
}
