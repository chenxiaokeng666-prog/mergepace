package web

import (
	"fmt"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/mergerule"
)

// The count is the one Risky gives file by file, kept per repository, tree
// and risky-files list, at most riskyCountMax of them.
func TestRiskyCountCache(t *testing.T) {
	t.Parallel()
	tree := func(commit string, paths ...string) *pickerTree {
		tr := &pickerTree{codehost.NewTree(paths, true)}
		tr.Commit = commit
		return tr
	}
	t1 := tree("c1", "go.mod", "internal/store/migrations/1.sql", "README.md", "web/x.go")
	own := mergerule.Policy{Found: []string{"web/**"}}
	var c riskyCounts
	p := mergerule.Policy{}
	if n := c.count("o/r", t1, p); n != 2 {
		t.Fatalf("count %d, want 2 (go.mod, the migration)", n)
	}
	// Same repository, tree and list: the kept count.
	c.byKey[firstKey(&c)].Value.(*riskyCountEntry).n = 99
	if n := c.count("O/R", t1, p); n != 99 {
		t.Fatalf("count %d, want the kept 99", n)
	}
	// Another list or another tree: counted again.
	if n := c.count("o/r", t1, own); n != 3 {
		t.Fatalf("with web/** found: %d, want 3", n)
	}
	if n := c.count("o/r", tree("c2", "README.md"), p); n != 0 {
		t.Fatalf("new tree: %d, want 0", n)
	}
	// Bounded.
	for i := range riskyCountMax + 10 {
		c.count(fmt.Sprintf("o/r%d", i), t1, p)
	}
	if c.order.Len() != riskyCountMax || len(c.byKey) != riskyCountMax {
		t.Fatalf("kept %d (%d), want %d", c.order.Len(), len(c.byKey), riskyCountMax)
	}
	// No commit: counted, not kept.
	var d riskyCounts
	if n := d.count("o/r", tree("", "a.sql"), p); n != 1 || d.order.Len() != 0 {
		t.Fatalf("no commit: %d, kept %d", n, d.order.Len())
	}
}

func firstKey(c *riskyCounts) riskyCountKey {
	return c.order.Front().Value.(*riskyCountEntry).key
}

// BenchmarkRiskyCount is a Rules page build's risky-files count on a large
// tree: the first build, then the repeated one from the cache.
func BenchmarkRiskyCount(b *testing.B) {
	var paths []string
	for i := range 20000 {
		paths = append(paths, fmt.Sprintf("services/svc%d/pkg%d/file%d.go", i%40, i%300, i))
	}
	tr := &pickerTree{codehost.NewTree(paths, true)}
	tr.Commit = "c1"
	p := mergerule.Policy{Found: []string{"go.mod", "go.sum", "**/*.pb.go", "package.json", "yarn.lock",
		"db/migrate/**", "api/**", "deploy/**", "**/*.proto", "internal/web/**"}}
	b.Run("uncached", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			p.RiskyFiles(tr.Files)
		}
	})
	b.Run("cached", func(b *testing.B) {
		var c riskyCounts
		c.count("o/r", tr, p)
		b.ReportAllocs()
		for b.Loop() {
			c.count("o/r", tr, p)
		}
	})
}
