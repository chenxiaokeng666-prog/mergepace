package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A read of a repository's levels bounds its wait through pageWait, never
// the bare constant, so page tests on a busy runner see the whole page
// (#6004).
func TestLevelsReadWaitGoesThroughPageWait(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, "levelsReadWait)") && !strings.Contains(line, "pageWait(levelsReadWait)") {
				t.Errorf("%s:%d: wrap the wait in pageWait: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}
