package match

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// notDocsCode is es without the docs-code patterns every repository gets
// (TestFindDocsCode).
func notDocsCode(es []Entry) []Entry {
	var out []Entry
	for _, e := range es {
		if !IsDocsCode(e.Pattern) {
			out = append(out, e)
		}
	}
	return out
}

func pats(es []Entry) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Pattern)
	}
	return out
}

func TestFindEcosystems(t *testing.T) {
	tests := []struct {
		name       string
		tree       []string
		risky, gen []string
	}{
		{"go", []string{"go.mod", "go.sum", "main.go", "api/x.pb.go"},
			[]string{"go.mod", "go.sum"}, []string{"**/*.pb.go"}},
		{"js", []string{"package.json", "yarn.lock", "dist/a.js", "prisma/schema.prisma", "prisma/migrations/1/m.sql"},
			[]string{"package.json", "yarn.lock", "prisma/schema.prisma", "prisma/migrations/**"}, []string{"dist/**"}},
		{"python", []string{"pyproject.toml", "uv.lock", "alembic/env.py", "a_pb2.py"},
			[]string{"pyproject.toml", "uv.lock", "alembic/**"}, []string{"**/*_pb2.py"}},
		{"python requirements", []string{"requirements-dev.txt"},
			[]string{"requirements*.txt"}, nil},
		{"rust", []string{"Cargo.toml", "Cargo.lock", "target/debug/x"},
			[]string{"Cargo.lock", "Cargo.toml"}, []string{"target/**"}},
		{"ruby", []string{"Gemfile", "db/migrate/1.rb", "db/schema.rb"},
			[]string{"Gemfile", "db/schema.rb", "db/migrate/**"}, nil},
		{"java", []string{"build.gradle.kts", "gradle/wrapper/g.properties", "build/x.class"},
			[]string{"build.gradle.kts", "gradle/**"}, []string{"build/**"}},
		{"dotnet", []string{"App.csproj", "Migrations/1.cs", "obj/a.dll"},
			[]string{"*.csproj", "Migrations/**"}, []string{"obj/**"}},
		{"php", []string{"composer.json", "composer.lock", "vendor/a/b.php"},
			[]string{"composer.json", "composer.lock"}, []string{"vendor/**"}},
		{"elixir", []string{"mix.exs", "mix.lock", "priv/repo/migrations/1.exs", "_build/x"},
			[]string{"mix.exs", "mix.lock", "priv/repo/migrations/**"}, []string{"_build/**"}},
		{"no marker, nothing", []string{"dist/a.js", "yarn.lock", "README.md"}, nil, nil},
		{"folder absent, not listed", []string{"go.mod"}, []string{"go.mod"}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := Find(Input{Tree: tc.tree})
			if got := pats(notDocsCode(f.Risky)); !reflect.DeepEqual(got, tc.risky) {
				t.Errorf("risky = %v, want %v", got, tc.risky)
			}
			if got := pats(f.Generated); !reflect.DeepEqual(got, tc.gen) {
				t.Errorf("generated = %v, want %v", got, tc.gen)
			}
		})
	}
}

func TestFindMonorepo(t *testing.T) {
	f := Find(Input{Tree: []string{
		"web/package.json", "web/dist/a.js", "svc/go.mod", "svc/go.sum", "tools/cli/go.mod", "README.md",
	}})
	want := []string{"svc/go.mod", "svc/go.sum", "web/package.json", "tools/cli/go.mod"}
	if got := pats(notDocsCode(f.Risky)); !reflect.DeepEqual(got, want) {
		t.Errorf("risky = %v, want %v", got, want)
	}
	if got := pats(f.Generated); !reflect.DeepEqual(got, []string{"web/dist/**"}) {
		t.Errorf("generated = %v", got)
	}
	if notDocsCode(f.Risky)[0].From != "svc/go.mod" {
		t.Errorf("from = %q", notDocsCode(f.Risky)[0].From)
	}
}

func TestFindGitattributes(t *testing.T) {
	ga := `# comment
*.pb.go linguist-generated
gen/** linguist-generated=true
/api/out.go -linguist-generated
keep.txt linguist-generated=false
other.txt text eol=lf
"quoted path" linguist-generated
[attr]macro linguist-generated
bad[ linguist-generated
dup.go linguist-generated
dup.go -linguist-generated
/root.go linguist-generated

`
	f := Find(Input{Tree: []string{".gitattributes"}, GitAttributes: ga})
	want := []string{"**/*.pb.go", "root.go", "gen/**"}
	if got := pats(f.Generated); !reflect.DeepEqual(got, want) {
		t.Errorf("generated = %v, want %v", got, want)
	}
	if got := pats(notDocsCode(f.Risky)); !reflect.DeepEqual(got, []string{".gitattributes"}) {
		t.Errorf("risky = %v", got)
	}
}

func TestFindCodeowners(t *testing.T) {
	co := `# owners
* @everyone
/docs/ @org/docs
/src/auth @alice
*.sql dba@example.com
/lonely
!negated @x
weird\path @x
bad[ @x
/ok/*.go @x # trailing
//double @x
`
	f := Find(Input{Tree: []string{".github/CODEOWNERS"}, Codeowners: co})
	want := []string{"**/*.sql", ".github/CODEOWNERS", "docs/**", "ok/*.go", "src/auth", "src/auth/**"}
	if got := pats(notDocsCode(f.Risky)); !reflect.DeepEqual(got, want) {
		t.Errorf("risky = %v, want %v", got, want)
	}
}

func TestFindOddInputNeverFails(t *testing.T) {
	f := Find(Input{
		Tree:          []string{"", "/", "a//b", "a/b/", "\x00"},
		GitAttributes: "\x00\xff\n   \n\t\n linguist-generated\n@@@ linguist-generated",
		Codeowners:    "@only\n   \n#\n\x00 @x",
	})
	_ = f
	// Only the docs-code patterns every repository gets.
	if got := Find(Input{}); len(got.Risky) != len(DocsCode) || len(got.Generated) != 0 {
		t.Errorf("empty input found %v", got)
	}
}

func TestFindCapKeepsClosestToRoot(t *testing.T) {
	t.Parallel()
	tree := []string{"go.mod"}
	for i := 0; i < 250; i++ {
		tree = append(tree, fmt.Sprintf("p%03d/a/b/go.mod", i))
	}
	f := Find(Input{Tree: tree})
	own := notDocsCode(f.Risky)
	if len(own) != MaxOwnFound || f.MoreRisky != 251-MaxOwnFound || len(f.Risky) != MaxFound {
		t.Fatalf("got %d own entries (%d in all), more %d", len(own), len(f.Risky), f.MoreRisky)
	}
	if own[0].Pattern != "go.mod" {
		t.Errorf("root entry not kept first: %v", own[0])
	}
	if own[MaxOwnFound-1].Pattern != fmt.Sprintf("p%03d/a/b/go.mod", MaxOwnFound-2) {
		t.Errorf("last kept = %v", own[MaxOwnFound-1])
	}
}

// #1858: the docs-code patterns every repository gets never take the place
// of one of its own entries, with or without a docs folder.
func TestFindDocsCodeOutsideCap(t *testing.T) {
	t.Parallel()
	var deep, owners []string
	for i := 0; i < MaxOwnFound; i++ {
		deep = append(deep, fmt.Sprintf("p%03d/a/go.mod", i))
		owners = append(owners, fmt.Sprintf("src/team%03d/** @org/t%d", i, i))
	}
	for name, in := range map[string]Input{
		"deep, no docs folder":   {Tree: deep},
		"deep, root docs folder": {Tree: append(append([]string{}, deep...), "docs/index.md", "docs/conf.py")},
		"CODEOWNERS":             {Codeowners: strings.Join(owners, "\n")},
	} {
		f := Find(in)
		if f.MoreRisky != 0 || len(f.Risky) > MaxFound {
			t.Errorf("%s: %d entries, more %d", name, len(f.Risky), f.MoreRisky)
		}
		if n := len(f.Risky) - len(notDocsCode(f.Risky)); n != len(DocsCode) {
			t.Errorf("%s: %d docs-code entries, want %d", name, n, len(DocsCode))
		}
		for _, want := range []string{"p199/a/go.mod", "src/team199/**"} {
			if strings.HasPrefix(want, "p") != (name != "CODEOWNERS") {
				continue
			}
			if !slices.ContainsFunc(f.Risky, func(e Entry) bool { return e.Pattern == want }) {
				t.Errorf("%s: %s dropped", name, want)
			}
		}
		for i := 1; i < len(f.Risky); i++ {
			a, b := f.Risky[i-1].Pattern, f.Risky[i].Pattern
			if Depth(a) > Depth(b) || Depth(a) == Depth(b) && a >= b {
				t.Fatalf("%s: not in order at %d: %s, %s", name, i, a, b)
			}
		}
	}
}

func TestFindDeterministic(t *testing.T) {
	tree := []string{"b/go.mod", "a/go.mod", "a/package.json", "x/y/Cargo.toml"}
	a := Find(Input{Tree: tree})
	for i := 0; i < 20; i++ {
		if b := Find(Input{Tree: tree}); !reflect.DeepEqual(a, b) {
			t.Fatal("output changed between runs")
		}
	}
}

func TestFoundEntriesMatchWithGlob(t *testing.T) {
	f := Find(Input{Tree: []string{"web/package.json", "web/dist/a.js"}})
	if !Any(pats(f.Generated), "web/dist/a.js") || !Any(pats(f.Risky), "web/package.json") {
		t.Errorf("found patterns don't match their own files: %v", f)
	}
}

// Depth counts the plain folders before the first wildcard; the code host's
// merged lists order by it too.
func TestDepth(t *testing.T) {
	for p, want := range map[string]int{
		"**/x":          0,
		"go.sum":        0,
		"a/b/x.go":      2,
		"a/*/x.go":      1,
		"web/dist/**":   2,
		"a/b?/c/x":      1,
		"[ab]/c/x":      0,
		"docs/api/*.md": 2,
	} {
		if got := Depth(p); got != want {
			t.Errorf("Depth(%q) = %d, want %d", p, got, want)
		}
	}
}

// Every repository gets each pattern for code under a docs folder once, as
// "**/docs/<pattern>", whether or not it has a docs folder yet: a pull
// request may add one, at any depth (#1653, #1858).
func TestFindDocsCode(t *testing.T) {
	t.Parallel()
	trees := map[string][]string{
		"three docs folders": {"docs/a.md", "site/docs/b.md", "a/b/docs/c.md", "README.md"},
		"no docs folder":     {"README.md", "doc/a.md", "src/docs.go", "mydocs/x.js"},
		"empty":              nil,
	}
	for name, tree := range trees {
		f := Find(Input{Tree: tree})
		if got, want := pats(f.Risky), DocsCodeAnywhere(); !reflect.DeepEqual(sortedCopy(got), sortedCopy(want)) {
			t.Errorf("%s: risky %v, want each docs-code pattern once %v", name, got, want)
		}
		for _, e := range f.Risky {
			if e.From != "docs" {
				t.Errorf("%s: %s from %q, want docs", name, e.Pattern, e.From)
			}
		}
		for _, file := range []string{"docs/conf.py", "docs/.vitepress/config.ts", "site/docs/assets/app.js", "docs/_config.yml",
			"tools/docs/hooks.js", "docs/mkdocs.yml", "a/b/docs/c/mkdocs.yml"} {
			if !Any(pats(f.Risky), file) {
				t.Errorf("%s: %s not risky", name, file)
			}
		}
		for _, file := range []string{"docs/a.md", "docs/img/a.png", "docs/img/logo.svg", "README.md", "mkdocs.yml", "src/docs.go"} {
			if Any(pats(f.Risky), file) {
				t.Errorf("%s: %s risky", name, file)
			}
		}
	}
	for _, p := range DocsCodeAnywhere() {
		if !IsDocsCode(p) || !IsDocsCode(strings.ToUpper(p)) {
			t.Errorf("IsDocsCode(%q) = false", p)
		}
	}
	for _, p := range []string{"docs/**/*.py", "**/docs/**", "**/*.py", "site/docs/**/*.py"} {
		if IsDocsCode(p) {
			t.Errorf("IsDocsCode(%q) = true", p)
		}
	}
}

func sortedCopy(l []string) []string {
	out := slices.Clone(l)
	slices.Sort(out)
	return out
}
