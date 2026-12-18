package store

import (
	"context"
	"testing"
	"time"
)

// The sweep's facts are kept per repository (any case) and read back by
// any copy; two copies' writes merge by time (the later check, listing
// and event win); closed pull requests' rows go when the open list is
// known; ForgetAllPulls drops them all; quiet and past-the-cap repositories
// go with their pull requests (#3697).
func TestSweepFacts(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	stop := t0.Add(-7 * 24 * time.Hour)
	read := func(repo string, most int) (SweepRepo, map[int]SweepPull) {
		t.Helper()
		r, pulls, err := db.SweepFacts(ctx, repo, most)
		if err != nil {
			t.Fatal(err)
		}
		out := map[int]SweepPull{}
		for _, p := range pulls {
			out[p.Number] = p
		}
		return r, out
	}
	save := func(stopBefore time.Time, mostRepos, mostPulls int, saves ...SweepSave) {
		t.Helper()
		if err := db.SaveSweepFacts(ctx, SweepBatch{Saves: saves, StopBefore: stopBefore, MostRepos: mostRepos, MostPulls: mostPulls}); err != nil {
			t.Fatal(err)
		}
	}

	if r, pulls := read("acme/app", 10); r.Found || len(pulls) != 0 {
		t.Fatalf("before any save: %+v %v", r, pulls)
	}
	if err := db.SaveSweepFacts(ctx, SweepBatch{Saves: []SweepSave{{Repo: "acme/app"}}, StopBefore: stop, MostRepos: 10, MostPulls: 10}); err == nil {
		t.Fatal("saved a repository without its last activity")
	}
	if err := db.SaveSweepFacts(ctx, SweepBatch{Saves: []SweepSave{{Active: t0}}, StopBefore: stop, MostRepos: 10, MostPulls: 10}); err == nil {
		t.Fatal("saved facts naming no repository")
	}

	save(stop, 10, 10, SweepSave{Repo: "Acme/App", Active: t0, Listed: t0, Busy: true, Pulls: []SweepPull{
		{Number: 1, Head: "s1", CheckedAt: t0, CISince: t0.Add(-time.Minute)},
		{Number: 2, Head: "s2", CheckedAt: t0, Failed: true, EventAt: t0.Add(-time.Minute)},
		{Number: 3, EventAt: t0}, // an event, no check yet
		{Number: 4},              // nothing to keep
	}})
	r, pulls := read("ACME/app", 10)
	if !r.Found || !r.Active.Equal(t0) || !r.Listed.Equal(t0) || !r.Busy {
		t.Fatalf("pace read back: %+v", r)
	}
	if p := pulls[1]; p.Head != "s1" || !p.CheckedAt.Equal(t0) || !p.CISince.Equal(t0.Add(-time.Minute)) || p.Failed || !p.EventAt.IsZero() {
		t.Fatalf("#1 read back: %+v", p)
	}
	if p := pulls[2]; p.Head != "s2" || !p.Failed || !p.EventAt.Equal(t0.Add(-time.Minute)) {
		t.Fatalf("#2 read back: %+v", p)
	}
	if p, ok := pulls[3]; !ok || p.Head != "" || !p.CheckedAt.IsZero() || !p.EventAt.Equal(t0) {
		t.Fatalf("#3 (event only) read back: %+v %v", p, ok)
	}
	if _, ok := pulls[4]; ok || len(pulls) != 3 {
		t.Fatalf("rows read back: %v", pulls)
	}
	if r, _ := read("acme/other", 10); r.Found {
		t.Fatal("another repository's facts were read")
	}

	// Another copy saves older facts: the later ones stay. A newer event
	// on #1 and a newer check on #3 are merged in.
	save(stop, 10, 10, SweepSave{Repo: "acme/app", Active: t0.Add(-time.Hour), Listed: t0.Add(-time.Hour), Busy: false, Pulls: []SweepPull{
		{Number: 1, Head: "old", CheckedAt: t0.Add(-time.Hour), EventAt: t0.Add(time.Minute)},
		{Number: 3, Head: "s3", CheckedAt: t0.Add(2 * time.Minute)},
	}})
	r, pulls = read("acme/app", 10)
	if !r.Active.Equal(t0) || !r.Listed.Equal(t0) || !r.Busy {
		t.Fatalf("older pace replaced the newer: %+v", r)
	}
	if p := pulls[1]; p.Head != "s1" || !p.CheckedAt.Equal(t0) || !p.CISince.Equal(t0.Add(-time.Minute)) || !p.EventAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("#1 after an older check and a newer event: %+v", p)
	}
	if p := pulls[3]; p.Head != "s3" || !p.CheckedAt.Equal(t0.Add(2*time.Minute)) || !p.EventAt.Equal(t0) {
		t.Fatalf("#3 after its first check: %+v", p)
	}
	// A newer check on #1 replaces head, wait and result; a newer listing
	// its busy; a save without a listing keeps the listing.
	save(stop, 10, 10, SweepSave{Repo: "acme/app", Active: t0.Add(time.Hour), Listed: t0.Add(time.Hour), Busy: false, Pulls: []SweepPull{
		{Number: 1, Head: "s1b", CheckedAt: t0.Add(time.Hour), Failed: true},
	}})
	save(stop, 10, 10, SweepSave{Repo: "acme/app", Active: t0.Add(2 * time.Hour), Busy: true})
	r, pulls = read("acme/app", 10)
	if !r.Active.Equal(t0.Add(2*time.Hour)) || !r.Listed.Equal(t0.Add(time.Hour)) || r.Busy {
		t.Fatalf("pace after newer saves: %+v", r)
	}
	if p := pulls[1]; p.Head != "s1b" || !p.CISince.IsZero() || !p.Failed || !p.EventAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("#1 after a newer check: %+v", p)
	}

	// The listing says only #1 and #3 are open: #2's row goes.
	save(stop, 10, 10, SweepSave{Repo: "acme/app", Active: t0.Add(2 * time.Hour), Open: []int{1, 3}, OpenKnown: true})
	if _, pulls = read("acme/app", 10); len(pulls) != 2 || pulls[2].Number != 0 {
		t.Fatalf("closed pull request's row kept: %v", pulls)
	}
	// None open: all go.
	save(stop, 10, 10, SweepSave{Repo: "acme/app", Active: t0.Add(2 * time.Hour), OpenKnown: true})
	if _, pulls = read("acme/app", 10); len(pulls) != 0 {
		t.Fatalf("rows kept with nothing open: %v", pulls)
	}
	// ForgetAllPulls drops every pull request's row saved before, of every
	// repository, keeping the ones in the save.
	save(stop, 10, 10, SweepSave{Repo: "acme/app", Active: t0.Add(2 * time.Hour), Pulls: []SweepPull{{Number: 5, Head: "s5", CheckedAt: t0}, {Number: 6, Head: "s6", CheckedAt: t0}}},
		SweepSave{Repo: "acme/z", Active: t0, Pulls: []SweepPull{{Number: 1, Head: "z", CheckedAt: t0}}})
	if err := db.SaveSweepFacts(ctx, SweepBatch{ForgetAllPulls: true, StopBefore: stop, MostRepos: 10, MostPulls: 10,
		Saves: []SweepSave{{Repo: "acme/app", Active: t0.Add(2 * time.Hour), Pulls: []SweepPull{{Number: 6, EventAt: t0.Add(time.Hour)}}}}}); err != nil {
		t.Fatal(err)
	}
	if _, pulls = read("acme/app", 10); len(pulls) != 1 || pulls[6].Head != "" || !pulls[6].CheckedAt.IsZero() {
		t.Fatalf("after ForgetAllPulls: %v", pulls)
	}
	if r, pulls := read("acme/z", 10); !r.Found || len(pulls) != 0 {
		t.Fatalf("after ForgetAllPulls another repository kept %v (found %v)", pulls, r.Found)
	}

	// Past mostPulls the oldest rows go; a read returns at most most.
	for i := 1; i <= 4; i++ {
		save(stop, 10, 3, SweepSave{Repo: "acme/app", Active: t0.Add(2 * time.Hour), Pulls: []SweepPull{{Number: 10 + i, Head: "h", CheckedAt: t0.Add(time.Duration(i) * time.Hour)}}})
	}
	if _, pulls = read("acme/app", 10); len(pulls) != 3 || pulls[12].Number == 0 || pulls[13].Number == 0 || pulls[14].Number == 0 {
		t.Fatalf("past the cap: %v, want #12-#14", pulls)
	}
	if _, pulls = read("acme/app", 2); len(pulls) != 2 || pulls[14].Number == 0 || pulls[13].Number == 0 {
		t.Fatalf("read of 2: %v, want the latest two", pulls)
	}

	// A repository quiet past the stop goes with its rows; past mostRepos
	// the quietest go.
	save(stop, 10, 10, SweepSave{Repo: "acme/quiet", Active: stop.Add(time.Hour), Pulls: []SweepPull{{Number: 1, Head: "q", CheckedAt: stop.Add(time.Hour)}}})
	save(stop.Add(2*time.Hour), 10, 10)
	if r, pulls := read("acme/quiet", 10); r.Found || len(pulls) != 0 {
		t.Fatalf("a stopped repository's facts kept: %+v %v", r, pulls)
	}
	save(stop, 10, 10, SweepSave{Repo: "acme/b", Active: t0.Add(-time.Hour), Pulls: []SweepPull{{Number: 1, Head: "b", CheckedAt: t0}}})
	save(stop, 1, 10, SweepSave{Repo: "acme/c", Active: t0.Add(-2 * time.Hour)})
	if r, pulls := read("acme/b", 10); r.Found || len(pulls) != 0 {
		t.Fatalf("past the repositories' cap acme/b kept: %+v %v", r, pulls)
	}
	if r, _ := read("acme/app", 10); !r.Found {
		t.Fatal("past the cap the most active repository was dropped")
	}
}
