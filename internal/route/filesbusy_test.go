package route

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

func TestFilesBusy(t *testing.T) {
	ctx := context.Background()
	f := &fake{
		open: []github.PullRequest{{Number: 7}, {Number: 8}, {Number: 9}},
		files: map[int][]string{
			7: {"internal/store/store.go"},
			8: {"internal/store/store.go", "docs/a.md"},
			9: {"docs/z.md"},
		},
	}
	r := newRouter(t, f)

	// Another open pull request changes the same file: both change it
	// already, so fixing either adds no overlap and neither waits for the
	// other (#1148: two such pull requests each waited for the other).
	if by, _, busy, err := r.FilesBusy(ctx, "acme/app", 7); err != nil || busy {
		t.Fatalf("PR 7: by %q busy %v err %v, want free: PR #8 only shares a file #7 already changes", by, busy, err)
	}
	if by, _, busy, err := r.FilesBusy(ctx, "acme/app", 8); err != nil || busy {
		t.Fatalf("PR 8: by %q busy %v err %v, want free", by, busy, err)
	}
	// A claim on one of its files still holds it.
	if _, err := r.Leases.Grant("acme/app", "builder-3", "#41", []string{"internal/store/store.go"}, time.Hour, now); err != nil {
		t.Fatal(err)
	}
	by, blocker, busy, err := r.FilesBusy(ctx, "acme/app", 7)
	if err != nil || !busy || by != "builder-3 on #41" || blocker != "#41" {
		t.Fatalf("PR 7 after claim: by %q blocker %q busy %v err %v, want builder-3 on #41", by, blocker, busy, err)
	}
	// Nothing else touches PR 9's files.
	if _, _, busy, err := r.FilesBusy(ctx, "acme/app", 9); err != nil || busy {
		t.Fatalf("PR 9: busy %v err %v, want free", busy, err)
	}
	// A pull request that isn't open is never busy.
	if _, _, busy, _ := r.FilesBusy(ctx, "acme/app", 99); busy {
		t.Fatal("unknown PR reported busy")
	}
	// Another agent's claim holds PR 9's files.
	if _, err := r.Leases.Grant("acme/app", "builder-2", "#40", []string{"docs/**"}, time.Hour, now); err != nil {
		t.Fatal(err)
	}
	by, _, busy, err = r.FilesBusy(ctx, "acme/app", 9)
	if err != nil || !busy || by != "builder-2 on #40" {
		t.Fatalf("PR 9 after claim: by %q busy %v err %v", by, busy, err)
	}
	// A read error is returned so the caller can fail closed.
	f.down = true
	r2 := newRouter(t, f)
	if _, _, _, err := r2.FilesBusy(ctx, "acme/app", 7); err == nil {
		t.Fatal("want an error when the host is down")
	}
}

// doneElsewhereFake is an open pull request #20 saying "Fixes #155" that
// changes main.go, and recent pull requests as given.
func doneElsewhereFake(open github.PullRequest, recent ...github.PullRequest) *fake {
	open.Number = 20
	return &fake{
		open:   []github.PullRequest{open},
		files:  map[int][]string{20: {"cmd/main.go"}},
		recent: recent,
	}
}

func mergedBy(n int, base string, closes ...int) github.PullRequest {
	p := merged(1)
	p.Number, p.Closes = n, closes
	p.BaseRef = base
	return p
}

func TestFilesFreedWhenTaskDoneElsewhere(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	closed := mergedBy(30, "main", 155)
	closedNotMerged := mergedBy(30, "main", 155)
	closedNotMerged.MergedAt = nil
	fixesMain := github.PullRequest{Closes: []int{155}, Fixes: []string{"mergepace:fix-main"}}

	cases := []struct {
		name   string
		open   github.PullRequest
		recent []github.PullRequest
		freed  bool
	}{
		{"merged pull request closes the same issue", github.PullRequest{Closes: []int{155}}, []github.PullRequest{closed}, true},
		{"no merged pull request names it", github.PullRequest{Closes: []int{155}}, nil, false},
		{"the naming pull request closed without merging", github.PullRequest{Closes: []int{155}}, []github.PullRequest{closedNotMerged}, false},
		{"merged into another branch", github.PullRequest{Closes: []int{155}}, []github.PullRequest{mergedBy(30, "release", 155)}, false},
		{"only some issues covered", github.PullRequest{Closes: []int{155, 156}}, []github.PullRequest{closed}, false},
		{"all issues covered by two pull requests", github.PullRequest{Closes: []int{155, 156}}, []github.PullRequest{closed, mergedBy(31, "main", 156)}, true},
		{"closes nothing", github.PullRequest{}, []github.PullRequest{closed}, false},
		{"it is the merged pull request itself", github.PullRequest{Closes: []int{155}}, []github.PullRequest{mergedBy(20, "main", 155)}, false},
		{"it also fixes a Mergepace task", fixesMain, []github.PullRequest{closed}, false},
	}
	for _, c := range cases {
		f := doneElsewhereFake(c.open, c.recent...)
		r := newRouter(t, f)
		st, err := r.Status(ctx, "acme/app")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if shown := len(st.DoneElsewhere) == 1; shown != c.freed {
			t.Fatalf("%s: done elsewhere %+v, want listed %v", c.name, st.DoneElsewhere, c.freed)
		}
		if c.freed && (st.DoneElsewhere[0].PR != 20 || st.DoneElsewhere[0].Issue != 155 || st.DoneElsewhere[0].By != 30) {
			t.Fatalf("%s: done elsewhere %+v, want #20's task #155 done by #30", c.name, st.DoneElsewhere)
		}
		if listed := len(st.InFlight) == 1; listed == c.freed {
			t.Fatalf("%s: in_flight %+v, freed want %v", c.name, st.InFlight, c.freed)
		}
		// A claim on the same file for another task is given only when freed.
		res, err := r.Claim(ctx, "acme/app", "builder-1", "#900", []string{"cmd/main.go"})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := res.Status == Assigned; got != c.freed {
			t.Fatalf("%s: claim status %q, want assigned %v", c.name, res.Status, c.freed)
		}
	}
}

// Two open pull requests that each need a fixer and touch each other's files
// (a file and its test) would each wait for the other (#3847): the older one
// goes first, the newer one still waits for it, and a claim still holds both.
func TestFilesBusyAmongOlderGoesFirst(t *testing.T) {
	ctx := context.Background()
	f := &fake{
		open: []github.PullRequest{{Number: 7}, {Number: 8}},
		files: map[int][]string{
			7: {"x/a.go", "x/shared.go"},
			8: {"x/a_test.go", "x/shared.go"},
		},
	}
	r := newRouter(t, f)
	if _, _, busy, err := r.FilesBusy(ctx, "acme/app", 7); err != nil || !busy {
		t.Fatalf("without the waiting list PR 7 must stay held, busy %v err %v", busy, err)
	}
	waiting := map[int]bool{7: true, 8: true}
	if by, _, busy, err := r.FilesBusyAmong(ctx, "acme/app", 7, waiting); err != nil || busy {
		t.Fatalf("older PR 7: by %q busy %v err %v, want free", by, busy, err)
	}
	by, blocker, busy, err := r.FilesBusyAmong(ctx, "acme/app", 8, waiting)
	if err != nil || !busy || by != "PR #7" || blocker != "#7" {
		t.Fatalf("newer PR 8: by %q blocker %q busy %v err %v, want held by PR #7", by, blocker, busy, err)
	}
	// A newer pull request that needs no fixer still holds the older one's files.
	if _, _, busy, _ := r.FilesBusyAmong(ctx, "acme/app", 7, map[int]bool{7: true}); !busy {
		t.Fatal("PR 8 isn't waiting for a fixer: it still holds PR 7's files")
	}
	// An agent's claim still holds the older one.
	if _, err := r.Leases.Grant("acme/app", "builder-3", "#41", []string{"x/a_test.go"}, time.Hour, now); err != nil {
		t.Fatal(err)
	}
	by, _, busy, err = r.FilesBusyAmong(ctx, "acme/app", 7, waiting)
	if err != nil || !busy || by != "builder-3 on #41" {
		t.Fatalf("PR 7 after claim: by %q busy %v err %v", by, busy, err)
	}
}

// The builder started for the older pull request gets its claim although
// the newer pull request touches files of its own (#3847); the newer one's
// builder is refused while the older pull request is open.
func TestClaimOlderPullNotBlockedByNewer(t *testing.T) {
	f := baseFake()
	f.open = []github.PullRequest{samePull(7, "claude/10-a", "octo", 10), samePull(8, "claude/11-b", "octo", 11)}
	f.files = map[int][]string{7: {"x/a.go", "x/shared.go"}, 8: {"x/a_test.go", "x/shared.go"}}
	ctx := context.Background()
	for _, c := range []struct {
		task, path string
		waiting    map[int]bool
		status     string
	}{
		{"#10", "x/a.go", map[int]bool{7: true, 8: true}, Assigned},
		{"#10", "x/a.go", map[int]bool{7: true}, Conflict}, // #8 needs no fixer: it holds its files
		{"#10", "x/a.go", nil, Conflict},
		{"#11", "x/a_test.go", map[int]bool{7: true, 8: true}, Conflict},
	} {
		r := newRouter(t, f)
		r.NoteFixersWaiting("acme/app", c.waiting)
		res, err := r.Claim(ctx, "acme/app", "octo/builder-1", c.task, []string{c.path, "x/shared.go"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != c.status {
			t.Errorf("claim %s: got %s (%q), want %s", c.task, res.Status, res.Reason, c.status)
		}
	}
}

// A pull request whose task is set aside holds no files for another pull
// request's fixer; a live pull request or a claim still does (#4831).
func TestFilesBusySetAside(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	lim := TaskLimits{ReviewRounds: 3}
	build := func(rounds int) *Router {
		f := &fake{
			issues: []github.Issue{{Number: 40, Title: "Set aside", Body: "Paths: a/**"}},
			open: []github.PullRequest{
				samePull(36, "claude/40-work", "claude[bot]", 40),
				samePull(50, "claude/other", "claude[bot]"),
			},
			files:  map[int][]string{36: {"a/**"}, 50: {"a/x.go"}},
			recent: []github.PullRequest{merged(1), merged(1.5), merged(2)},
		}
		r := newRouter(t, f)
		r.Holds = holdsFake{lim: lim, rounds: map[string]int{"#40": rounds}}
		return r
	}
	if by, _, busy, err := build(2).FilesBusy(ctx, "acme/app", 50); err != nil || !busy || by != "PR #36" {
		t.Fatalf("live PR: by %q busy %v err %v, want held by PR #36", by, busy, err)
	}
	r := build(3)
	if by, _, busy, err := r.FilesBusy(ctx, "acme/app", 50); err != nil || busy {
		t.Fatalf("set aside: by %q busy %v err %v, want free", by, busy, err)
	}
	if _, err := r.Leases.Grant("acme/app", "builder-3", "#41", []string{"a/x.go"}, time.Hour, now); err != nil {
		t.Fatal(err)
	}
	if by, _, busy, err := r.FilesBusy(ctx, "acme/app", 50); err != nil || !busy || by != "builder-3 on #41" {
		t.Fatalf("claim: by %q busy %v err %v, want held by the claim", by, busy, err)
	}
}
