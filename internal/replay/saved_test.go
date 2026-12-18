package replay

import (
	"bytes"
	"compress/gzip"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
)

// A kept list saved by one server copy and loaded into a new one (#3452):
// the new copy's first read asks only for what changed since, and gives
// the same report as a read in full.
func TestSavedListSurvivesARestart(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	f := newFakeHost(t)
	history(f, now)
	var before Store
	from, to := now.Add(-7*24*time.Hour), now
	cachedRead(t, before.For("o/r"), f, from, to)
	data, err := before.For("o/r").Export()
	if err != nil || len(data) == 0 {
		t.Fatalf("export: %d bytes, %v", len(data), err)
	}

	// A new copy: nothing kept until the saved list is loaded.
	var after Store
	c := after.For("o/r")
	if !c.Empty() {
		t.Fatal("a new copy keeps a list")
	}
	later := now.Add(10 * time.Minute)
	if ok, err := c.Import(data, later); err != nil || !ok {
		t.Fatalf("import: %v %v", ok, err)
	}
	if ok, _ := c.Import(data, later); ok {
		t.Fatal("imported over a kept list")
	}
	f.add(102, now.Add(time.Minute), now.Add(time.Minute), time.Time{}, "claude/new1", "b.go")
	f.reset()
	got := cachedRead(t, c, f, later.Add(-7*24*time.Hour), later)
	if n := f.count("files"); n != 1 {
		t.Errorf("read after the restart made %d file calls, want 1 (the new pull request)", n)
	}
	if n := f.count("pulls"); n != 1 {
		t.Errorf("read after the restart made %d list calls, want 1", n)
	}
	sameReport(t, got, fullRead(t, f, later.Add(-7*24*time.Hour), later))
}

// Nothing kept exports nothing; bad or foreign data loads nothing.
func TestSavedListEdges(t *testing.T) {
	t.Parallel()
	var s Store
	c := s.For("o/r")
	if data, err := c.Export(); err != nil || data != nil {
		t.Fatalf("empty cache exported %d bytes, %v", len(data), err)
	}
	if ok, err := c.Import(nil, time.Now()); ok || err != nil {
		t.Fatalf("nil data: %v %v", ok, err)
	}
	if ok, err := c.Import([]byte("not gzip"), time.Now()); ok || err == nil {
		t.Fatalf("bad data: %v %v", ok, err)
	}
	if !c.Empty() {
		t.Fatal("bad data filled the cache")
	}
}

// Merged answers from the kept list alone: merged pull requests with their
// files; false when empty or a merged pull request's files aren't read yet.
func TestCacheMerged(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	var s Store
	c := s.For("o/r")
	if _, ok := c.Merged(); ok {
		t.Fatal("an empty list answered")
	}
	mergedAt := now.Add(-time.Hour)
	c.readAt = now
	c.pulls = map[int]*kept{
		1: {pr: Pull{Change: codehost.Change{Number: 1, Title: "a", Merged: mergedAt}, Files: []string{"x.go"}}, hasFiles: true},
		2: {pr: Pull{Change: codehost.Change{Number: 2, Title: "open"}}},
	}
	got, ok := c.Merged()
	if !ok || len(got) != 1 || got[0].Number != 1 || got[0].Files[0] != "x.go" || !got[0].MergedAt.Equal(mergedAt) {
		t.Fatalf("Merged = %+v, %v", got, ok)
	}
	c.pulls[3] = &kept{pr: Pull{Change: codehost.Change{Number: 3, Merged: mergedAt}}}
	if got, ok := c.Merged(); ok || got != nil {
		t.Fatalf("files pending still answered: %+v", got)
	}
}

// A list saved before replay kept the neutral change type (format 1, whose
// pull requests were the code host's own) isn't read: the cache stays empty
// and the next read is in full, as after any restart without a saved list.
func TestSavedListOfAnOlderFormatIsRebuilt(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	old := `{"v":1,"from":"2026-11-14T12:00:00Z","read_at":"2026-11-21T11:00:00Z","pulls":[` +
		`{"pr":{"number":7,"title":"t","created_at":"2026-11-20T10:00:00Z","updated_at":"2026-11-20T11:00:00Z","head":{"ref":"claude/x"}},"has_files":true}]}`
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write([]byte(old))
	zw.Close()

	var s Store
	c := s.For("o/r")
	if ok, err := c.Import(buf.Bytes(), now); ok || err != nil {
		t.Fatalf("import of the older format = %v, %v; want it left alone", ok, err)
	}
	if !c.Empty() {
		t.Fatal("the older format filled the cache")
	}

	// The next read is in full and gives the same numbers as a plain read.
	f := newFakeHost(t)
	history(f, now)
	from := now.Add(-7 * 24 * time.Hour)
	sameReport(t, cachedRead(t, c, f, from, now), fullRead(t, f, from, now))
	if n := f.count("files"); n < 8 {
		t.Errorf("the read after an older list made %d file calls, want every pull request's", n)
	}
}

// What Export writes loads back to the same change: times, merge commit and
// files survive the saved form.
func TestSavedFormKeepsTheChange(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	f := newFakeHost(t)
	merged := now.Add(-time.Hour)
	f.Put(fakeRepoID, codehost.Change{Number: 5, Title: "t", Head: "claude/x", Created: merged.Add(-time.Hour), Updated: merged, Closed: merged, Merged: merged, MergeSHA: "abc", State: codehost.ChangeMerged}, codehost.Files{Paths: []string{"a.go"}})
	var a, b Store
	cachedRead(t, a.For("o/r"), f, now.Add(-7*24*time.Hour), now)
	data, err := a.For("o/r").Export()
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := b.For("o/r").Import(data, now); !ok || err != nil {
		t.Fatalf("import = %v, %v", ok, err)
	}
	got := b.For("o/r").pulls[5]
	if got == nil || got.pr.MergeSHA != "abc" || !got.pr.Merged.Equal(merged) || len(got.pr.Files) != 1 || !got.hasFiles {
		t.Fatalf("loaded %+v", got)
	}
}
