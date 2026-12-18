package setupcheck

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSaved is the database two server copies share.
type fakeSaved struct {
	mu      sync.Mutex
	m       map[string]Result
	fail    error
	reads   int
	batches int // LoadSetups calls
	kept    []string
	saves   int
}

func (s *fakeSaved) SaveSetup(_ context.Context, res Result) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return s.fail
	}
	s.saves++
	k := strings.ToLower(res.Repo)
	old, ok := s.m[k]
	noted := old.Noted.Merge(res.Noted)
	if ok && old.Checked.After(res.Checked) {
		old.Noted = noted
		s.m[k] = old
		return nil
	}
	res.Noted = noted
	s.m[k] = res
	return nil
}

func (s *fakeSaved) LoadSetup(_ context.Context, repo string) (Result, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if s.fail != nil {
		return Result{}, false, s.fail
	}
	res, ok := s.m[strings.ToLower(repo)]
	return res, ok, nil
}

func (s *fakeSaved) LoadSetups(_ context.Context, repos []string) (map[string]Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.batches++
	if s.fail != nil {
		return nil, s.fail
	}
	out := map[string]Result{}
	for _, r := range repos {
		if res, ok := s.m[strings.ToLower(r)]; ok {
			out[strings.ToLower(r)] = res
		}
	}
	return out, nil
}

func (s *fakeSaved) KeepSetup(_ context.Context, repos []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return s.fail
	}
	s.kept = append([]string(nil), repos...)
	keep := map[string]bool{}
	for _, r := range repos {
		keep[strings.ToLower(r)] = true
	}
	for k := range s.m {
		if !keep[k] {
			delete(s.m, k)
		}
	}
	return nil
}

// Two server copies on one database: the copy that runs the checks saves
// each result, and the other shows the same rows without checking; a
// "Check again" on the other copy is saved and shown by the first. Reads
// within savedFresh cost one database read; a round drops the results of
// uninstalled repositories from the database.
func TestSavedResultsAreSharedAcrossCopies(t *testing.T) {
	now := runAt
	clock := func() time.Time { return now }
	db := &fakeSaved{m: map[string]Result{}}
	h := &fakeHost{repos: []string{"acme/a", "acme/b"}}
	a := &Runner{Host: h, Settings: fakeSettings{}, Saved: db, Now: clock}
	b := &Runner{Host: h, Settings: fakeSettings{}, Saved: db, Now: clock}
	if _, _, ok := b.Latest("acme/a"); ok {
		t.Fatal("copy B has rows before any check")
	}
	runRounds(t, a, 2)
	now = now.Add(savedFresh) // B read "none yet" just now: it reads again after savedFresh
	rows, checked, ok := b.Latest("Acme/A")
	if !ok || len(rows) != 10 || !checked.Equal(runAt) {
		t.Fatalf("copy B: %d rows checked %v (%v), want copy A's", len(rows), checked, ok)
	}
	db.mu.Lock()
	reads := db.reads
	db.mu.Unlock()
	b.Latest("acme/a")
	b.Latest("acme/a")
	db.mu.Lock()
	if db.reads != reads {
		t.Errorf("%d database reads within savedFresh, want none", db.reads-reads)
	}
	db.mu.Unlock()

	now = now.Add(time.Minute)
	if _, err := b.Refresh(context.Background(), "acme/b"); err != nil {
		t.Fatal(err)
	}
	if _, checked, ok := a.Latest("acme/b"); !ok || !checked.Equal(now) {
		t.Fatalf("copy A after B's Check again: checked %v (%v), want %v", checked, ok, now)
	}

	// The database can't be read: each copy shows its own rows.
	db.mu.Lock()
	db.fail = errors.New("connection refused")
	db.mu.Unlock()
	now = now.Add(time.Minute)
	if _, _, ok := a.Latest("acme/a"); !ok {
		t.Fatal("copy A shows nothing while the database can't be read")
	}
	db.mu.Lock()
	db.fail = nil
	db.mu.Unlock()

	h.mu.Lock()
	h.repos = []string{"acme/a"}
	h.mu.Unlock()
	runRounds(t, a, 1)
	db.mu.Lock()
	defer db.mu.Unlock()
	if _, ok := db.m["acme/b"]; ok {
		t.Fatalf("the uninstalled repository's rows stay saved: %v", db.kept)
	}
}

// A result saved before another copy's newer one never replaces it.
func TestOlderResultDoesntReplaceANewerOne(t *testing.T) {
	now := runAt
	db := &fakeSaved{m: map[string]Result{"acme/a": {Repo: "acme/a", Rows: []Row{{Key: "x"}}, Checked: runAt.Add(time.Hour)}}}
	h := &fakeHost{repos: []string{"acme/a"}}
	r := &Runner{Host: h, Settings: fakeSettings{}, Saved: db, Now: func() time.Time { return now }}
	if _, err := r.Refresh(context.Background(), "acme/a"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(savedFresh) // Refresh's save counts as a read: read again after savedFresh
	rows, checked, ok := r.Latest("acme/a")
	if !ok || !checked.Equal(runAt.Add(time.Hour)) || len(rows) != 1 {
		t.Fatalf("Latest: %d rows checked %v, want the newer saved one", len(rows), checked)
	}
}

// When the saved results can't be read, Latest shows memory's and doesn't
// try again for savedOff, for any repository, so a page listing many
// repositories doesn't wait savedTimeout for each. Once it can, it reads
// them again.
func TestLatestBacksOffWhenSavedIsDown(t *testing.T) {
	now := runAt
	db := &fakeSaved{m: map[string]Result{"acme/b": {Repo: "acme/b", Rows: []Row{{Key: "x"}}, Checked: runAt}}, fail: errors.New("down")}
	r := &Runner{Host: &fakeHost{}, Saved: db, Now: func() time.Time { return now }}
	reads := func() int {
		db.mu.Lock()
		defer db.mu.Unlock()
		return db.reads
	}
	for _, repo := range []string{"acme/a", "acme/b", "acme/c", "acme/a"} {
		if _, _, ok := r.Latest(repo); ok {
			t.Fatalf("%s: rows while nothing is known", repo)
		}
	}
	if n := reads(); n != 1 {
		t.Fatalf("%d reads while the saved results are down, want 1", n)
	}
	db.mu.Lock()
	db.fail = nil
	db.mu.Unlock()
	now = now.Add(savedOff)
	if _, _, ok := r.Latest("acme/b"); !ok {
		t.Fatal("acme/b: the saved rows aren't read again once it's back")
	}
	if n := reads(); n != 2 {
		t.Fatalf("%d reads, want 2", n)
	}
}

// Prefetch reads many repositories' saved results in one call, so Latest
// then reads nothing per repository; repositories read within savedFresh
// aren't asked again, and a failed read turns the reads off for savedOff.
func TestPrefetchReadsManyAtOnce(t *testing.T) {
	now := runAt
	db := &fakeSaved{m: map[string]Result{
		"acme/a": {Repo: "acme/a", Rows: []Row{{Key: "x"}}, Checked: runAt},
		"acme/b": {Repo: "acme/b", Rows: []Row{{Key: "y"}, {Key: "z"}}, Checked: runAt},
	}}
	r := &Runner{Host: &fakeHost{}, Saved: db, Now: func() time.Time { return now }}
	counts := func() (reads, batches int) {
		db.mu.Lock()
		defer db.mu.Unlock()
		return db.reads, db.batches
	}
	r.Prefetch([]string{"Acme/A", "acme/b", "acme/c", "acme/a"})
	if rows, _, ok := r.Latest("acme/a"); !ok || len(rows) != 1 {
		t.Fatalf("acme/a: %v %v", rows, ok)
	}
	if rows, _, ok := r.Latest("ACME/B"); !ok || len(rows) != 2 {
		t.Fatalf("acme/b: %v %v", rows, ok)
	}
	if _, _, ok := r.Latest("acme/c"); ok {
		t.Fatal("acme/c: rows with none saved")
	}
	if reads, batches := counts(); reads != 0 || batches != 1 {
		t.Fatalf("%d reads, %d batches; want one batch and no single reads", reads, batches)
	}
	// Within savedFresh nothing is asked again.
	r.Prefetch([]string{"acme/a", "acme/b"})
	if _, batches := counts(); batches != 1 {
		t.Fatalf("%d batches within savedFresh, want 1", batches)
	}
	// Down: one failed read, then none for savedOff, Prefetch's or Latest's.
	now = now.Add(savedFresh)
	db.mu.Lock()
	db.fail = errors.New("down")
	db.mu.Unlock()
	r.Prefetch([]string{"acme/a", "acme/b"})
	r.Prefetch([]string{"acme/a", "acme/b"})
	if rows, _, ok := r.Latest("acme/a"); !ok || len(rows) != 1 {
		t.Fatalf("acme/a while down: memory's rows not shown: %v %v", rows, ok)
	}
	if reads, batches := counts(); reads != 0 || batches != 2 {
		t.Fatalf("while down: %d reads, %d batches; want no more after the failed one", reads, batches)
	}
	// Without Saved it does nothing.
	(&Runner{Host: &fakeHost{}}).Prefetch([]string{"acme/a"})
}
