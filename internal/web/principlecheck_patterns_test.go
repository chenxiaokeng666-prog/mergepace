package web

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agentrules"
	"github.com/mergepace/mergepace/internal/principles"
)

// memPatterns is an in-memory PrinciplePatternStore, shared by the server
// copies of a test like the database; fail makes every call fail.
type memPatterns struct {
	mu    sync.Mutex
	rows  map[string]principles.Patterns
	fail  bool
	saves int
}

func (m *memPatterns) PrinciplePatterns(_ context.Context, repo string) (principles.Patterns, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return principles.Patterns{}, false, fmt.Errorf("database away")
	}
	p, ok := m.rows[strings.ToLower(repo)]
	return p, ok, nil
}

func (m *memPatterns) UpdatePrinciplePatterns(_ context.Context, repo string, fn func(principles.Patterns, bool) (principles.Patterns, bool)) (principles.Patterns, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return principles.Patterns{}, fmt.Errorf("database away")
	}
	key := strings.ToLower(repo)
	saved, ok := m.rows[key]
	next, changed := fn(saved, ok)
	if !changed {
		return saved, nil
	}
	if m.rows == nil {
		m.rows = map[string]principles.Patterns{}
	}
	m.rows[key] = next
	m.saves++
	return next, nil
}

func (m *memPatterns) setFail(on bool) {
	m.mu.Lock()
	m.fail = on
	m.mu.Unlock()
}

// patternsServer is a server copy keeping its patterns in db (nil: none).
func patternsServer(db PrinciplePatternStore) *Server {
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if db != nil {
		s.KeepPrinciplePatterns(db)
	}
	return s
}

// The code and test patterns code_without_tests uses are those in force
// (#3677): the first whole find is kept as found; then a new test pattern
// waits for an admin and doesn't count, while a new code pattern applies
// at once; a restart or another copy keeps the same ones; and patterns
// that can't be read fall back to the last ones read here, or fail closed.
func TestPrinciplePatternsInForce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := &memPatterns{}
	app := patternsServer(db)
	tree := []string{"main.go", "main_test.go", "web/app.js", "web/app.test.js"}
	p, known, sure := app.patternsInForce(ctx, "acme/app", tree, true, true)
	if !known || !sure || !slices.Equal(p.Tests, []string{"**/*_test.go", "**/*.test.js"}) || len(p.Waiting) != 0 {
		t.Fatalf("first find = %+v known %v sure %v, want everything found in force", p, known, sure)
	}
	// Someone adds spec files and Python: the spec pattern waits, Python's
	// code pattern applies at once (and its test pattern waits).
	tree = append(tree, "web/b.spec.js", "tools/x.py")
	p, _, _ = app.patternsInForce(ctx, "acme/app", tree, true, true)
	if !slices.Contains(p.Code, "**/*.py") || slices.Contains(p.Tests, "**/*.spec.js") || !slices.Equal(p.Waiting, []string{"**/*.spec.js", "**/test_*.py"}) {
		t.Fatalf("after new files = %+v", p)
	}
	in := principleIn{Input: principles.Input{Files: []principles.File{{Path: "web/b.js"}, {Path: "web/b.spec.js"}}, Found: p.Pairs()}, patterns: &p}
	rule := agentrules.Rule{Principle: agentrules.Principle{CheckedBy: agentrules.ByRule, Check: &principles.Check{Kind: principles.CodeWithoutTests}}}
	r := evaluatePrinciple(rule, in)
	if r.Outcome != principles.Fail || !strings.Contains(r.Reason, "web/b.spec.js is a new kind of test file, **/*.spec.js, that counts once an admin accepts it") {
		t.Fatalf("a waiting test pattern = %+v, want it not to count, and to say why", r)
	}
	in.Files = []principles.File{{Path: "tools/x.py"}}
	if r := evaluatePrinciple(rule, in); r.Outcome != principles.Fail || strings.Contains(r.Reason, "new kind") {
		t.Fatalf("new code pattern = %+v, want it in force at once", r)
	}
	// Another copy, or this one after a restart, keeps the same ones: the
	// spec pattern isn't new again, nor in force on its own.
	other := patternsServer(db)
	saves := db.saves
	q, known, _ := other.patternsInForce(ctx, "acme/app", tree, true, true)
	if !known || db.saves != saves || !slices.Equal(q.Tests, p.Tests) || !slices.Equal(q.Waiting, p.Waiting) {
		t.Fatalf("after a restart = %+v (saves %d → %d), want %+v", q, saves, db.saves, p)
	}
	// Once accepted, it counts.
	at := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	db.UpdatePrinciplePatterns(ctx, "acme/app", func(p principles.Patterns, _ bool) (principles.Patterns, bool) {
		return p.Accept("**/*.spec.js", "octo", at)
	})
	q, _, _ = other.patternsInForce(ctx, "acme/app", tree, true, true)
	in = principleIn{Input: principles.Input{Files: []principles.File{{Path: "web/b.js"}, {Path: "web/b.spec.js"}}, Found: q.Pairs()}, patterns: &q}
	if r := evaluatePrinciple(rule, in); r.Outcome != principles.Pass {
		t.Fatalf("an accepted test pattern = %+v, want it to count", r)
	}
	// The tree can't be read: the saved patterns are used, not kept.
	if q, known, sure := other.patternsInForce(ctx, "acme/app", nil, false, false); !known || sure || !slices.Contains(q.Tests, "**/*.spec.js") {
		t.Fatalf("tree unread = %+v known %v sure %v, want the saved ones", q, known, sure)
	}
	// The database can't be read: the patterns last read here are used
	// (a newly found test pattern still waits); a copy that read none
	// fails closed.
	db.setFail(true)
	q, known, sure = other.patternsInForce(ctx, "acme/app", append(tree, "a/b_spec.rb"), true, true)
	if !known || sure || !slices.Contains(q.Tests, "**/*.spec.js") || slices.Contains(q.Tests, "**/*_spec.rb") {
		t.Fatalf("database away = %+v known %v sure %v, want the last ones read here", q, known, sure)
	}
	if _, known, _ := patternsServer(db).patternsInForce(ctx, "acme/app", tree, true, true); known {
		t.Fatal("database away with nothing read here: patterns known, want fail closed")
	}
	if _, ok := patternsServer(db).savedPatterns(ctx, "acme/app"); ok {
		t.Fatal("saved patterns read while the database is away")
	}
	db.setFail(false)
	// Nothing saved and nothing read: not known (fail closed). A first
	// find from a tree cut short is used, but not saved.
	if _, known, _ := app.patternsInForce(ctx, "acme/web", nil, false, false); known {
		t.Fatal("nothing saved and nothing read: patterns known")
	}
	if p, known, sure := app.patternsInForce(ctx, "acme/web", []string{"a.go", "a_test.go"}, true, false); !known || sure || len(p.Tests) != 1 {
		t.Fatalf("first find from a cut tree = %+v known %v sure %v", p, known, sure)
	}
	if _, ok, _ := db.PrinciplePatterns(ctx, "acme/web"); ok {
		t.Fatal("a first find from a tree cut short was saved")
	}
}

// Without a database the patterns in force are kept in memory, the same
// way: a new test pattern waits there too.
func TestPrinciplePatternsInMemory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	app := patternsServer(nil)
	if _, known, _ := app.patternsInForce(ctx, "acme/app", nil, false, false); known {
		t.Fatal("nothing read: patterns known")
	}
	app.patternsInForce(ctx, "acme/app", []string{"a.go", "a_test.go"}, true, true)
	p, known, _ := app.patternsInForce(ctx, "acme/app", []string{"a.go", "a_test.go", "testdata/x.py"}, true, true)
	if !known || slices.Contains(p.Tests, "**/tests/**/*.py") || !slices.Contains(p.Code, "**/*.py") || len(p.Waiting) != 1 {
		t.Fatalf("in memory = %+v", p)
	}
	if saved, ok := app.savedPatterns(ctx, "acme/app"); !ok || !slices.Equal(saved.Code, p.Code) {
		t.Fatalf("saved = %+v %v", saved, ok)
	}
}

// The saved results hold only under the same patterns in force: a new
// code pattern or an accepted test pattern makes another version, a
// waiting one doesn't.
func TestPrinciplePatternsVersion(t *testing.T) {
	t.Parallel()
	base := principles.Patterns{Code: []string{"**/*.go"}, Tests: []string{"**/*_test.go"}}
	v := withPatterns("k", base)
	waiting := base
	waiting.Waiting = []string{"**/*.spec.js"}
	if withPatterns("k", waiting) != v {
		t.Error("a waiting test pattern changed the version")
	}
	more := base
	more.Code = append(slices.Clone(base.Code), "**/*.py")
	accepted := base
	accepted.Tests = append(slices.Clone(base.Tests), "**/*.spec.js")
	if withPatterns("k", more) == v || withPatterns("k", accepted) == v || withPatterns("j", base) == v {
		t.Error("the version didn't change with the patterns in force or the principles")
	}
}

// On the check (#3677): a test pattern found after the first find doesn't
// count until an admin accepts it, the line says why, and once it is
// accepted the head is decided again and passes.
func TestPrinciplePatternsOnTheCheck(t *testing.T) {
	t.Parallel()
	db := &memPatterns{}
	blocks := []agentrules.Block{rulePrinciple("p1", "Tests with code", agentrules.BlockMerge, principles.Check{Kind: principles.CodeWithoutTests})}
	jsFiles := `[{"filename":"web/b.js","status":"modified","additions":1,"deletions":0,"changes":1,"patch":"@@ -1 +1,2 @@\n a\n+b"},` +
		`{"filename":"web/b.spec.js","status":"added","additions":1,"deletions":0,"changes":1,"patch":"@@ -0,0 +1 @@\n+b"}]`
	site := func(tree ...string) (*Server, func() []string) {
		app, h, _, sums, _ := principleSite(t, blocks)
		h.mu.Lock()
		h.files = jsFiles
		h.mu.Unlock()
		app.pickerHost = &pickerFake{head: "h1", paths: tree}
		app.KeepPrinciplePatterns(db)
		return app, sums
	}
	// The first copy finds the repository's tests as *.test.js.
	first, _ := site("web/a.js", "web/a.test.js")
	run42(t, first)
	// Spec files arrive on the default branch; another copy reads them.
	app, sums := site("web/a.js", "web/a.test.js", "web/c.spec.js")
	run42(t, app)
	sum := lastOf(t, sums())
	if !strings.Contains(sum, "✗ Tests with code") || !strings.Contains(sum, "web/b.spec.js is a new kind of test file, **/*.spec.js, that counts once an admin accepts it") {
		t.Fatalf("a newly found test pattern counted, or the line doesn't say why:\n%s", sum)
	}
	if p, _, _ := db.PrinciplePatterns(context.Background(), "acme/app"); !slices.Equal(p.Waiting, []string{"**/*.spec.js"}) {
		t.Fatalf("saved %+v, want **/*.spec.js waiting", p)
	}
	// An admin accepts it: the same head is decided again, and passes.
	db.UpdatePrinciplePatterns(context.Background(), "acme/app", func(p principles.Patterns, _ bool) (principles.Patterns, bool) {
		return p.Accept("**/*.spec.js", "octo", time.Now())
	})
	q := app.queue()
	q.mu.Lock()
	q.last = map[string]postedCheck{}
	q.mu.Unlock()
	app.forgetMerge("acme/app")
	run42(t, app)
	if sum := lastOf(t, sums()); !strings.Contains(sum, "✓ Tests with code") {
		t.Fatalf("an accepted test pattern didn't count:\n%s", sum)
	}
}

// #3787: a Rust-only repository (no code pattern found, so nothing found
// in force) with the check's own Rust pair later gets JS files: *.test.js
// waits for an admin, so a pull request changing a Rust file and adding a
// JS test still fails.
func TestPrinciplePatternsAfterEmptyFind(t *testing.T) {
	t.Parallel()
	db := &memPatterns{}
	check := principles.Check{Kind: principles.CodeWithoutTests, Pairs: []principles.Pair{{Code: "**/*.rs", Test: "**/tests/**"}}}
	blocks := []agentrules.Block{rulePrinciple("p1", "Tests with code", agentrules.BlockMerge, check)}
	prFiles := `[{"filename":"src/lib.rs","status":"modified","additions":1,"deletions":0,"changes":1,"patch":"@@ -1 +1,2 @@\n a\n+b"},` +
		`{"filename":"web/a.test.js","status":"added","additions":1,"deletions":0,"changes":1,"patch":"@@ -0,0 +1 @@\n+b"}]`
	site := func(tree ...string) (*Server, func() []string) {
		app, h, _, sums, _ := principleSite(t, blocks)
		h.mu.Lock()
		h.files = prFiles
		h.mu.Unlock()
		app.pickerHost = &pickerFake{head: "h1", paths: tree}
		app.KeepPrinciplePatterns(db)
		return app, sums
	}
	first, sums := site("src/lib.rs", "tests/lib.rs")
	run42(t, first)
	if sum := lastOf(t, sums()); !strings.Contains(sum, "✗ Tests with code") {
		t.Fatalf("Rust change with a JS test before JS arrives passed:\n%s", sum)
	}
	if p, have, _ := db.PrinciplePatterns(context.Background(), "acme/app"); !have || !p.Empty() {
		t.Fatalf("saved %+v %v, want an empty find saved", p, have)
	}
	app, sums := site("src/lib.rs", "tests/lib.rs", "web/a.js", "web/a.test.js")
	run42(t, app)
	if sum := lastOf(t, sums()); !strings.Contains(sum, "✗ Tests with code") {
		t.Fatalf("a test pattern found after an empty find counted at once:\n%s", sum)
	}
	if p, _, _ := db.PrinciplePatterns(context.Background(), "acme/app"); !slices.Equal(p.Waiting, []string{"**/*.test.js"}) || len(p.Tests) != 0 {
		t.Fatalf("saved %+v, want **/*.test.js waiting", p)
	}
}
