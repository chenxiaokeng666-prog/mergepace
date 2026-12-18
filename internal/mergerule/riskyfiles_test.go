package mergerule

import (
	"fmt"
	"testing"
)

// riskyFilesOneByOne is what RiskyFiles must equal: Risky on each file.
func riskyFilesOneByOne(p Policy, files []string) int {
	n := 0
	for _, f := range files {
		if p.Risky(Facts{Files: []string{f}}) {
			n++
		}
	}
	return n
}

func TestRiskyFilesMatchesRisky(t *testing.T) {
	t.Parallel()
	files := []string{
		"README.md", "internal/store/migrations/0013_x.sql", "Internal/Web/api.go", "MIGRATIONS/a",
		"docs/conf.py", "Docs/Index.MD", "web/docs/.vitepress/config.mts", ".github/workflows/ci.yml",
		".GitHub/x", "a/b/AGENTS.md", "a/b/agents.MD", "go.mod", "GO.MOD", "src/σ/x.go", "src/Σ/x.go",
		"", "/", "a//b", "ok/file.go", "infra/main.tf", "x/Payments/y",
	}
	for name, p := range map[string]Policy{
		"none":     {},
		"own rule": {Rules: []Rule{{When: Cond{Touches: []string{"internal/web/**", RiskyMarker}}}}},
		"found":    {Found: []string{"go.mod", "src/Σ/**", "**/*.MD"}},
		"bad":      {Rules: []Rule{{When: Cond{Touches: []string{"a/[b"}}}}},
	} {
		if got, want := p.RiskyFiles(files), riskyFilesOneByOne(p, files); got != want {
			t.Errorf("%s: RiskyFiles = %d, Risky one by one = %d", name, got, want)
		}
	}
	if got := (Policy{Rules: []Rule{{When: Cond{Touches: []string{"a/[b"}}}}}).RiskyFiles(files); got != len(files) {
		t.Errorf("an unreadable pattern counts every file: got %d of %d", got, len(files))
	}
}

func BenchmarkRiskyCount(b *testing.B) {
	p := Policy{Rules: []Rule{{When: Cond{Touches: []string{"internal/web/**", "**/*.proto", "api/**", "deploy/**"}}}},
		Found: []string{"go.mod", "go.sum", "**/*.pb.go", "package.json", "yarn.lock", "db/migrate/**"}}
	files := make([]string, 0, 20000)
	for i := range 20000 {
		files = append(files, fmt.Sprintf("services/svc%d/internal/pkg%d/file%d.go", i%40, i%300, i))
	}
	b.Run("one by one", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			riskyFilesOneByOne(p, files)
		}
	})
	b.Run("RiskyFiles", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			p.RiskyFiles(files)
		}
	})
}
