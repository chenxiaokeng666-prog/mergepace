package route

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
)

func TestClaim(t *testing.T) {
	r := newRouter(t, baseFake())
	res, _ := r.Claim(context.Background(), "acme/app", "builder-1", "fix-login", []string{"backend/api/**"})
	if res.Status != Conflict {
		t.Fatalf("got %s, want conflict with PR #7", res.Status)
	}
	res, _ = r.Claim(context.Background(), "acme/app", "builder-1", "fix-css", []string{"web/src/app.css"})
	if res.Status != Assigned || res.Lease == nil {
		t.Fatalf("got %+v, want assigned", res)
	}
	// Another agent can't claim the same file.
	res, _ = r.Claim(context.Background(), "acme/app", "builder-2", "restyle", []string{"web/src/*.css"})
	if res.Status != Conflict || res.Skipped[0].With != "builder-1 on fix-css" {
		t.Fatalf("got %+v, want conflict with builder-1", res)
	}
	if k := res.Skipped[0]; k.Kind != SkipFiles || len(k.Blockers) != 1 || k.Blockers[0] != "fix-css" {
		t.Fatalf("skip kind %q blockers %v, want files, [fix-css]", k.Kind, k.Blockers)
	}
}

func TestClaimOwnPullDoesNotClash(t *testing.T) {
	d := ownFake()
	r := newRouter(t, d)
	ctx := context.Background()
	paths := []string{"internal/web/merge.go", "docs/merge-rules.md"}

	res, err := r.Claim(ctx, "acme/app", "octo/builder-b", "#35", paths)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Lease == nil || res.Lease.From != "" {
		t.Fatalf("got %+v, want assigned despite its own PR #36", res)
	}
	// Found by "Closes #35": the answer names it and its branch.
	if res.Own == nil || *res.Own != (OwnPull{Number: 36, Branch: "claude/35-reviewer-count"}) {
		t.Fatalf("own pull = %+v, want #36 on claude/35-reviewer-count", res.Own)
	}

	// An unrelated pull request still clashes: PR #36 doesn't fix #12 (it
	// only mentions it).
	res, _ = r.Claim(ctx, "acme/app", "octo/builder-c", "#12", []string{"docs/merge-rules.md"})
	if res.Status != Conflict || res.Own != nil {
		t.Fatalf("got %+v, want a conflict without an own pull request", res)
	}
	// So does PR #7 for a task it doesn't fix.
	res, _ = r.Claim(ctx, "acme/app", "rival/builder-1", "#99", []string{"api/openapi.yaml"})
	if res.Status != Conflict || res.Skipped[0].With != "PR #7" {
		t.Fatalf("got %+v, want a conflict with PR #7", res)
	}
}

// #1148: two open pull requests changing the same file each waited for
// the other, so neither got a builder to fix its review. A fix of one may
// claim the files its pull request already changes; files it doesn't
// change yet still clash with the other pull request, and claims still
// clash with everything.
func TestClaimOwnPullSharedFileWithAnotherPull(t *testing.T) {
	f := ownFake()
	f.open = append(f.open, samePull(40, "claude/39-other", "claude[bot]", 39))
	f.files[40] = []string{"internal/web/merge.go", "docs/other.md"}
	r := newRouter(t, f)
	clock := now
	r.Now = func() time.Time { return clock }
	ctx := context.Background()

	res, err := r.Claim(ctx, "acme/app", "octo/builder-b", "#35", []string{"internal/web/merge.go", "docs/merge-rules.md"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned {
		t.Fatalf("got %+v, want assigned: #40 only shares a file #36 already changes", res)
	}
	if err := r.Leases.Release(res.Lease.ID); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(releaseGrace) // past the hold on work just handed in (#2258)
	// And the other way round: #40's fix isn't held by #36.
	res, _ = r.Claim(ctx, "acme/app", "octo/builder-c", "#39", []string{"internal/web/merge.go"})
	if res.Status != Assigned {
		t.Fatalf("got %+v, want #39's fix assigned", res)
	}
	if err := r.Leases.Release(res.Lease.ID); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(releaseGrace) // past the hold on work just handed in (#2258)
	// A glob over #36's file is matched the same way: #40 only shares
	// that file, so it doesn't block (#1153).
	res, _ = r.Claim(ctx, "acme/app", "octo/builder-b", "#35", []string{"internal/web/**"})
	if res.Status != Assigned {
		t.Fatalf("glob: got %+v, want assigned: #40 shares only a file #36 already changes", res)
	}
	if err := r.Leases.Release(res.Lease.ID); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(releaseGrace) // past the hold on work just handed in (#2258)
	// A glob over a file #36 doesn't change yet still clashes with #40.
	res, _ = r.Claim(ctx, "acme/app", "octo/builder-b", "#35", []string{"docs/**"})
	if res.Status != Conflict || res.Skipped[0].With != "PR #40" {
		t.Fatalf("glob: got %+v, want a conflict with PR #40 for docs/other.md", res)
	}
	// A file #36 doesn't change yet still clashes with #40.
	res, _ = r.Claim(ctx, "acme/app", "octo/builder-b", "#35", []string{"internal/web/merge.go", "docs/other.md"})
	if res.Status != Conflict || res.Skipped[0].With != "PR #40" {
		t.Fatalf("got %+v, want a conflict with PR #40 for docs/other.md", res)
	}
	// Another agent's claim still clashes, even on #36's own files.
	if _, err := r.Leases.Grant("acme/app", "rival/builder-9", "#77", []string{"internal/web/merge.go"}, time.Hour, now); err != nil {
		t.Fatal(err)
	}
	res, _ = r.Claim(ctx, "acme/app", "octo/builder-b", "#35", []string{"internal/web/merge.go"})
	if res.Status != Conflict || res.Skipped[0].With != "rival/builder-9 on #77" {
		t.Fatalf("got %+v, want a conflict with rival/builder-9's claim", res)
	}
}

func TestClaimOwnPullByBranch(t *testing.T) {
	f := baseFake()
	f.open[0] = samePull(7, "fix-login", "octo")
	r := newRouter(t, f) // nothing in the list says it fixes a task: the branch alone tells
	res, _ := r.Claim(context.Background(), "acme/app", "octo/builder-1", "fix-login", []string{"backend/api/**"})
	if res.Status != Assigned {
		t.Fatalf("got %+v, want assigned on its own branch", res)
	}
	if res.Own == nil || *res.Own != (OwnPull{Number: 7, Branch: "fix-login"}) {
		t.Fatalf("own pull = %+v, want #7 on fix-login", res.Own)
	}
	res, _ = r.Claim(context.Background(), "acme/app", "octo/builder-2", "fix-signup", []string{"backend/api/**"})
	if res.Status != Conflict {
		t.Fatalf("got %+v, want a conflict for another branch", res)
	}
}

// With more than one own pull request, the lowest number is named; a
// renewal names it too.
func TestClaimOwnPullLowestNumber(t *testing.T) {
	d := ownFake()
	d.open = append(d.open, samePull(40, "claude/35-again", "claude[bot]", 35), samePull(38, "claude/35-third", "claude[bot]", 35))
	d.files[40] = []string{"internal/web/merge.go"}
	d.files[38] = []string{"docs/merge-rules.md"}
	r := newRouter(t, d)
	ctx := context.Background()
	paths := []string{"internal/web/merge.go", "docs/merge-rules.md"}
	res, err := r.Claim(ctx, "acme/app", "octo/builder-b", "#35", paths)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Own == nil || res.Own.Number != 36 {
		t.Fatalf("got %+v own %+v, want assigned naming #36", res, res.Own)
	}
	res, _ = r.Claim(ctx, "acme/app", "octo/builder-b", "#35", paths)
	if res.Status != Assigned || res.Own == nil || res.Own.Number != 36 {
		t.Fatalf("renewal: got %+v own %+v, want #36", res, res.Own)
	}
}

// A claim with no pull request of its own names none.
func TestClaimWithoutOwnPull(t *testing.T) {
	r := newRouter(t, baseFake())
	res, err := r.Claim(context.Background(), "acme/app", "builder-1", "#11", []string{"web/src/settings/**"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Own != nil {
		t.Fatalf("got %+v own %+v, want assigned with no own pull request", res, res.Own)
	}
}

// #430: the task's own pull request is named even when it doesn't touch
// the claimed files yet (a review fix that needs one more file), from the
// open pull requests' list, without reading descriptions.
func TestClaimOwnPullNotTouchingThePaths(t *testing.T) {
	d := ownFake()
	addStrangers(d)
	r := newRouter(t, d)
	ctx := context.Background()

	// #4, #5 (forks) and #6 (default branch) also say they close #35 and
	// have lower numbers, but are never named.
	res, err := r.Claim(ctx, "acme/app", "octo/builder-b", "#35", []string{"internal/web/merge_test.go"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Own == nil || *res.Own != (OwnPull{Number: 36, Branch: "claude/35-reviewer-count"}) {
		t.Fatalf("got %+v own %+v, want assigned naming #36 on claude/35-reviewer-count", res, res.Own)
	}
	// A pull request for another task that doesn't touch the files isn't
	// named: #36 only mentions #12, and #7 fixes #10.
	res, _ = r.Claim(ctx, "acme/app", "octo/builder-c", "#12", []string{"web/src/other.ts"})
	if res.Status != Assigned || res.Own != nil {
		t.Fatalf("got %+v own %+v, want assigned with no own pull request", res, res.Own)
	}
	// The branch alone names it too (not fork #4 on the same branch name).
	res, _ = r.Claim(ctx, "acme/app", "octo/builder-d", "claude/35-reviewer-count", []string{"docs/other.md"})
	if res.Status != Assigned || res.Own == nil || res.Own.Number != 36 {
		t.Fatalf("by branch: got %+v own %+v, want #36", res, res.Own)
	}
	// The overlap check still decides what blocks: #7 fixes #10, but a
	// claim for #99 on its files is a conflict, and #7 isn't named.
	res, _ = r.Claim(ctx, "acme/app", "rival/builder-1", "#99", []string{"api/openapi.yaml"})
	if res.Status != Conflict || res.Own != nil || res.Skipped[0].With != "PR #7" {
		t.Fatalf("got %+v, want a conflict with PR #7", res)
	}
	// With only the strangers left, #35 has no own pull request.
	d.open = d.open[2:]
	r = newRouter(t, d)
	res, _ = r.Claim(ctx, "acme/app", "octo/builder-e", "#35", []string{"internal/web/merge_test.go"})
	if res.Status != Assigned || res.Own != nil {
		t.Fatalf("strangers only: got %+v own %+v, want assigned with no own pull request", res, res.Own)
	}
}

// A fork's pull request that touches the claimed files and says it fixes
// the task still blocks the claim, and isn't named.
func TestClaimForkPullTouchingThePathsBlocks(t *testing.T) {
	d := ownFake()
	addStrangers(d)
	r := newRouter(t, d)
	res, _ := r.Claim(context.Background(), "acme/app", "octo/builder-b", "#35", []string{"README.md"})
	if res.Status != Conflict || res.Own != nil || len(res.Skipped) == 0 {
		t.Fatalf("got %+v own %+v, want a conflict with no own pull request", res, res.Own)
	}
}

// Only a pull request the claimer may push to is its task's own: from the
// same repository, opened by the claimer's owner or by an account listed in
// agents.authors. Anyone else's pull request that says it fixes the task, or
// sits on a branch named like it, still blocks a claim on the files it
// touches, and is never named: an agent branch prefix (anyone with write
// access can use one) or another app's "[bot]" login isn't enough (#448).
func TestClaimOwnPullOnlyByOwnerOrListedAgent(t *testing.T) {
	f := baseFake()
	fork := samePull(9, "fix-login", "octo", 35)
	fork.Head.Repo = &github.Repo{FullName: "mallory/app"}
	f.open = []github.PullRequest{
		samePull(7, "fix-35", "alice", 35),             // a stranger's, saying "Fixes #35"
		samePull(8, "octo-35", "octo", 35),             // the claimer's owner's, not on an agent branch
		fork,                                           // a fork's, on the task's branch name, by "octo"
		samePull(11, "fix-signup", "alice"),            // a stranger's, on the task's branch name
		samePull(12, "agent/x", "alice", 40),           // a person's, on an agent branch prefix, saying "Fixes #40"
		samePull(13, "deps", "renovate[bot]", 41),      // another app's bot, saying "Fixes #41"
		samePull(14, "feature", "claude[bot]", 42),     // a listed agent account's
		samePull(15, "claude/43-x", "claude[bot]", 43), // a listed agent account's, on an agent branch
	}
	f.files = map[int][]string{7: {"api/a.go"}, 8: {"api/b.go"}, 9: {"api/c.go"}, 11: {"api/d.go"}, 12: {"api/e.go"},
		13: {"api/f.go"}, 14: {"api/g.go"}, 15: {"api/h.go"}}
	ctx := context.Background()
	for _, c := range []struct {
		agent, task, path string
		status            string
		own               int // 0: none
	}{
		{"octo/builder-1", "#35", "api/a.go", Conflict, 0}, // a stranger's "Fixes #35" blocks
		{"octo/builder-1", "#35", "api/b.go", Assigned, 8}, // the owner's own pull request
		{"rival/builder-1", "#35", "api/b.go", Conflict, 0},
		{"builder-1", "#35", "api/b.go", Conflict, 0},               // no owner: not octo's
		{"octo/builder-1", "fix-login", "api/c.go", Conflict, 0},    // a fork's, on the task's branch
		{"alice/builder-1", "fix-signup", "api/d.go", Assigned, 11}, // alice's agent: alice's pull request
		{"octo/builder-1", "fix-signup", "api/d.go", Conflict, 0},
		{"rival/builder-1", "#40", "api/e.go", Conflict, 0}, // an agent branch prefix alone: blocks, not own
		{"octo/builder-1", "#40", "api/e.go", Conflict, 0},
		{"alice/builder-1", "#40", "api/e.go", Assigned, 12}, // the claimer's owner's, whatever the branch
		{"rival/builder-1", "#41", "api/f.go", Conflict, 0},  // a "[bot]" login alone: blocks, not own
		{"rival/builder-1", "#42", "api/g.go", Assigned, 14}, // a listed account's: any claimer's
		{"octo/builder-1", "#43", "api/h.go", Assigned, 15},
		{"octo/builder-1", "#35", "api/z.go", Assigned, 8}, // not touching it: still named, never the stranger's #7
	} {
		r := newRouter(t, f)
		res, err := r.Claim(ctx, "acme/app", c.agent, c.task, []string{c.path})
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		if res.Own != nil {
			got = res.Own.Number
		}
		if res.Status != c.status || got != c.own {
			t.Errorf("%s claims %s on %s: got %s own #%d (%q), want %s own #%d", c.agent, c.task, c.path, res.Status, got, res.Reason, c.status, c.own)
		}
	}
}

// #1137: a claim for issue #N with the files of its author's pull request
// that says "Part of #N" (or "Fixes #N") is not refused as a clash with that
// pull request; the answer names it. Another account's claim on the same
// files still clashes (nothing gets looser for anyone else). "Part of"
// doesn't take the issue: its other parts are still handed out.
func TestClaimOwnPullPartOf(t *testing.T) {
	f := baseFake()
	partOf := samePull(20, "claude/11-repo-id-fill", "octo")
	partOf.PartOf = []int{11}
	f.open = []github.PullRequest{partOf, samePull(21, "claude/10-x", "octo", 10)}
	f.files = map[int][]string{20: {"web/src/settings/page.tsx"}, 21: {"api/openapi.yaml"}}
	ctx := context.Background()
	for _, c := range []struct {
		agent, task, path string
		status            string
		own               int // 0: none
	}{
		{"octo/builder-1", "#11", "web/src/settings/page.tsx", Assigned, 20}, // "Part of #11"
		{"octo/builder-1", "#10", "api/openapi.yaml", Assigned, 21},          // "Fixes #10"
		{"rival/builder-1", "#11", "web/src/settings/page.tsx", Conflict, 0},
		{"rival/builder-1", "#10", "api/openapi.yaml", Conflict, 0},
		{"octo/builder-1", "#12", "web/src/settings/page.tsx", Conflict, 0}, // another task: still blocked
	} {
		r := newRouter(t, f)
		res, err := r.Claim(ctx, "acme/app", c.agent, c.task, []string{c.path})
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		if res.Own != nil {
			got = res.Own.Number
		}
		if res.Status != c.status || got != c.own {
			t.Errorf("%s claims %s on %s: got %s own #%d (%q), want %s own #%d", c.agent, c.task, c.path, res.Status, got, res.Reason, c.status, c.own)
		}
	}

	// #11 is only partly done: it is still in the queue (#10 is taken by
	// its "Fixes" pull request).
	r := newRouter(t, f)
	q, err := r.Queue(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	refs := map[string]bool{}
	for _, tk := range q.Tasks {
		refs[tk.Ref] = true
	}
	if !refs["#11"] || refs["#10"] {
		t.Fatalf("queue = %+v, want #11 listed and #10 not", q.Tasks)
	}
}

// With the default config (no agents.authors), a "[bot]" account's pull
// request on an agent branch is nobody's own: it blocks the files it
// touches. A listed account counts whatever its letter case.
func TestClaimOwnPullListedAuthors(t *testing.T) {
	f := baseFake()
	f.open = []github.PullRequest{
		samePull(15, "claude/43-x", "claude[bot]", 43),
		samePull(16, "claude/44-x", "Claude[bot]", 44),
	}
	f.files = map[int][]string{15: {"api/h.go"}, 16: {"api/i.go"}}
	ctx := context.Background()
	for _, c := range []struct {
		name    string
		authors []string
		task    string
		path    string
		status  string
		own     int
	}{
		{"default config, a bot's pull request", nil, "#43", "api/h.go", Conflict, 0},
		{"default config, not touching it", nil, "#43", "api/z.go", Assigned, 0},
		{"listed in another letter case", []string{"claude[bot]"}, "#44", "api/i.go", Assigned, 16},
		{"listed as Claude[bot]", []string{"Claude[bot]"}, "#43", "api/h.go", Assigned, 15},
	} {
		r := newRouter(t, f)
		r.Config.Agents.Authors = c.authors
		res, err := r.Claim(ctx, "acme/app", "octo/builder-1", c.task, []string{c.path})
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		if res.Own != nil {
			got = res.Own.Number
		}
		if res.Status != c.status || got != c.own {
			t.Errorf("%s: got %s own #%d (%q), want %s own #%d", c.name, res.Status, got, res.Reason, c.status, c.own)
		}
	}
}

// #128's review: a fork's branch can be named main or like the task, so a
// fork's pull request saying "Fixes #N" never ends up in Own, even when it
// touches nothing claimed and is by the claimer's owner.
func TestClaimForkPullNeverOwn(t *testing.T) {
	f := baseFake()
	f.open = nil
	addStrangers(f) // #4, #5 from forks and #6 on main, all by octo, all "Closes #35"
	r := newRouter(t, f)
	for _, task := range []string{"#35", "claude/35-reviewer-count", "main"} {
		res, err := r.Claim(context.Background(), "acme/app", "octo/builder-b", task, []string{"docs/" + task + ".md"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != Assigned || res.Own != nil {
			t.Fatalf("%s: got %+v own %+v, want assigned with no own pull request", task, res, res.Own)
		}
	}
}

// Deciding a task's own pull request reads nothing more from the git host:
// claims within the cache time make no reads at all, and none of a single
// pull request.
func TestClaimOwnPullNoExtraReads(t *testing.T) {
	f := ownFake()
	addStrangers(f)
	r := newRouter(t, f)
	r.Src = pullCounter{fake: f, t: t}
	ctx := context.Background()
	if res, _ := r.Claim(ctx, "acme/app", "octo/builder-a", "#99", []string{"web/x.css"}); res.Status != Assigned {
		t.Fatalf("first claim: %+v", res)
	}
	repoReads, listReads := f.reads, f.pulls
	for i, c := range []struct{ task, path string }{
		{"#35", "internal/web/merge.go"}, {"#35", "README.md"}, {"#10", "api/openapi.yaml"}, {"#12", "docs/merge-rules.md"},
	} {
		r.Claim(ctx, "acme/app", fmt.Sprintf("octo/builder-%d", i), c.task, []string{c.path})
	}
	if f.reads != repoReads || f.pulls != listReads {
		t.Fatalf("claims read the git host again: %d repo and %d list reads, want %d and %d", f.reads, f.pulls, repoReads, listReads)
	}
}

func TestClaimAfterTheOldClaimExpired(t *testing.T) {
	d := ownFake()
	r := newRouter(t, d)
	r.Leases.Grant("acme/app", "octo/builder-a", "#35", []string{"internal/web/merge.go"}, time.Hour, now.Add(-2*time.Hour))
	res, err := r.Claim(context.Background(), "acme/app", "octo/builder-b", "#35", []string{"internal/web/merge.go"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Lease == nil || res.Lease.From != "" || res.Reason != "Claim granted." {
		t.Fatalf("got %+v, want a plain grant after the old claim ran out", res)
	}
}

// A pull request does a task when its branch is the task's name, or the
// issues the list says it closes (github.ClosedBy on its description)
// include the task; a closing word after a negation doesn't count.
func TestOwnPullsWording(t *testing.T) {
	cases := []struct {
		task, branch, body string
		want               bool
	}{
		{"#35", "x", "Closes #35", true},
		{"#35", "x", "fixes: #35.", true},
		{"#35", "x", "Resolved #35 and #36", true},
		{"#35", "x", "See #35", false},
		{"#35", "x", "Closes acme/app#35", false},
		{"#35", "x", "Closes #355", false},
		{"#35", "x", "Doesn't fix #35", false},
		{"#35", "x", "This won't close #35", false},
		{"#35", "x", "We don't resolve #35", false},
		{"#35", "x", "Does not fix #35", false},
		{"fix-login", "fix-login", "", true},
		{"fix-login", "fix-login-2", "Fixes fix-login", false},
		{"", "", "", false},
	}
	for _, c := range cases {
		snap := &snapshot{branch: "main", inFlight: []InFlight{{PR: 3, Branch: c.branch, closes: github.ClosedBy(c.body), listed: true}}}
		if _, got := ownPulls(snap, c.task, "octo/builder-1")[3]; got != c.want {
			t.Errorf("task %q, branch %q, description %q: own = %v, want %v", c.task, c.branch, c.body, got, c.want)
		}
	}
}

func TestClaimSaysWhichPathsMatchNoFile(t *testing.T) {
	f := baseFake()
	r, _ := listedRouter(t, f, "internal", "internal/route", "internal/route/route.go")
	res, err := r.Claim(context.Background(), "acme/app", "builder-1", "#84", []string{"internal/route/**", "internal/tasks/**"})
	if err != nil {
		t.Fatal(err)
	}
	want := "Claim granted. 1 of this task's paths matches no file yet (listed in unmatched_paths). If the task creates them, that's fine; otherwise ask for the issue to be corrected."
	if res.Status != Assigned || res.Reason != want {
		t.Fatalf("got %s %q", res.Status, res.Reason)
	}
	// A conflict says nothing about paths.
	res, _ = r.Claim(context.Background(), "acme/app", "builder-2", "#85", []string{"internal/tasks/x.go"})
	if res.Status != Conflict || strings.Contains(res.Reason, "match no file") {
		t.Fatalf("got %s %q", res.Status, res.Reason)
	}
}

// A task another agent holds is never handed out, whoever's claim it is,
// even when the claim's files don't overlap the task's.
func TestNextSkipsTaskHeldByAnyClaim(t *testing.T) {
	f := baseFake()
	r, _ := checkingRouter(t, f)
	ctx := context.Background()
	if res, _ := r.Claim(ctx, "acme/app", "other/builder-1", "#11", []string{"docs/notes.md"}); res.Status != Assigned {
		t.Fatalf("claim: %+v", res)
	}
	for _, agent := range []string{"me/builder-2", "other/builder-2"} {
		res, err := r.Next(ctx, "acme/app", agent)
		if err != nil || res.Task == nil || res.Task.Ref != "#12" {
			t.Fatalf("%s got %+v, %v; want #12 (#11 is held)", agent, res, err)
		}
		// Dropped, not given back: a claim given back holds its task for
		// a couple of minutes (TestNextHoldsTaskJustReleased).
		r.Leases.ReleaseTask("acme/app", "#12")
	}
}

// A task whose own pull request is open (it says it fixes the task) isn't
// handed out again, even when the pull request touches none of its files.
func TestNextSkipsTaskWithItsOwnPull(t *testing.T) {
	f := baseFake()
	f.open = append(f.open, samePull(8, "claude/11-x", "alice", 11))
	f.files[8] = []string{"README.md"}
	r, _ := checkingRouter(t, f)
	ctx := context.Background()
	res, err := r.Next(ctx, "acme/app", "builder-1")
	if err != nil || res.Task == nil || res.Task.Ref != "#12" {
		t.Fatalf("got %+v, %v; want #12 (#11 has PR #8)", res, err)
	}
	q, _ := r.Queue(ctx, "acme/app")
	for _, tk := range q.Tasks {
		if tk.Ref == "#11" {
			t.Fatalf("queue still lists #11: %+v", q.Tasks)
		}
	}
}

// Claims record who made them (WithHolder), and a claim another known
// holder made under the same agent name isn't handed back as yours.
func TestClaimsRecordTheHolder(t *testing.T) {
	r := newRouter(t, baseFake())
	a := WithHolder(context.Background(), "token:A")
	b := WithHolder(context.Background(), "token:B")
	res, err := r.Next(a, "acme/app", "builder-1")
	if err != nil || res.Status != Assigned || res.Lease.Holder != "token:A" {
		t.Fatalf("next as A: %+v %v", res, err)
	}
	held := res.Lease.ID
	if res, _ := r.Next(a, "acme/app", "builder-1"); res.Lease == nil || res.Lease.ID != held {
		t.Fatalf("next again as A: %+v, want its claim renewed", res)
	}
	// B asks a minute later, so A's claim is the oldest under builder-1.
	r.Now = func() time.Time { return now.Add(time.Minute) }
	if res, _ := r.Next(b, "acme/app", "builder-1"); res.Lease != nil && res.Lease.ID == held {
		t.Fatal("B got A's claim under the same name")
	}
	if res, _ := r.Claim(b, "acme/app", "builder-1", res.Task.Ref, res.Task.Paths); res.Status != Conflict {
		t.Fatalf("B claiming A's task under the same name: %+v, want conflict", res)
	}
	// A caller naming no holder keeps today's rules.
	if res, _ := r.Next(context.Background(), "acme/app", "builder-1"); res.Lease == nil || res.Lease.ID != held {
		t.Fatalf("next without a holder: %+v, want A's claim renewed", res)
	}
	if res, _ := r.Claim(a, "acme/app", "builder-9", "fix-css", []string{"web/src/app.css"}); res.Lease == nil || res.Lease.Holder != "token:A" {
		t.Fatalf("claim as A: %+v", res)
	}

	// A takeover records the new session's holder.
	d := ownFake()
	r = newRouter(t, d)
	if _, err := r.Leases.Grant("acme/app", "octo/builder-a", "#35", []string{"internal/web/merge.go"}, r.mustTTL("acme/app"), now.Add(-80*time.Minute)); err != nil {
		t.Fatal(err)
	}
	res, err = r.Claim(WithHolder(context.Background(), "account:7"), "acme/app", "octo/builder-b", "#35", []string{"internal/web/merge.go"})
	if err != nil || res.Status != Assigned || res.Lease.From != "octo/builder-a" || res.Lease.Holder != "account:7" {
		t.Fatalf("takeover: %+v %v", res, err)
	}
}

// Keys that share an agent name each count as an agent, so a shared name
// never gets around max_agents, and the board counts them all.
func TestSharedNameHoldersCountTowardsPace(t *testing.T) {
	f := baseFake()
	f.open = nil
	f.issues = []github.Issue{
		{Number: 1, Title: "a", Body: "Paths: a/**"},
		{Number: 2, Title: "b", Body: "Paths: b/**"},
		{Number: 3, Title: "c", Body: "Paths: c/**"},
	}
	r := newRouter(t, f)
	r.Config.Pace.MinAgents = 2
	r.Config.Pace.MaxAgents = 2
	holders := []string{"token:A", "token:B", "token:C"}
	assigned := 0
	for _, h := range holders {
		res, err := r.Next(WithHolder(context.Background(), h), "acme/app", "builder-1")
		if err != nil {
			t.Fatal(err)
		}
		if res.Status == Assigned {
			assigned++
		}
	}
	if assigned != 2 {
		t.Fatalf("%d holders named builder-1 started with max_agents 2, want 2", assigned)
	}
	if got := len(r.Leases.Active("acme/app", now)); got != 2 {
		t.Fatalf("%d claims active, want 2", got)
	}

	r.Config.Pace.MaxAgents = 3
	r.Config.Pace.MinAgents = 3
	for _, h := range holders {
		if res, err := r.Next(WithHolder(context.Background(), h), "acme/app", "builder-1"); err != nil || res.Status != Assigned {
			t.Fatalf("next as %s with max_agents 3: %+v %v", h, res, err)
		}
	}
	st, err := r.Status(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if st.Agents != 3 {
		t.Fatalf("board shows %d agents, want 3 (one per holder)", st.Agents)
	}
}

// A fork's "Fixes #N" is outside text: it doesn't hold #N back from
// next_task, while a same-repository pull request that says it does.
func TestNextForkPullDoesNotHoldTaskBack(t *testing.T) {
	forkPull := func(n int) github.PullRequest {
		p := github.PullRequest{Number: n, Closes: []int{11}}
		p.Head.Ref, p.Head.Repo = "claude/11-x", &github.Repo{FullName: "mallory/app"}
		p.Base.Repo = &github.Repo{FullName: "acme/app"}
		return p
	}
	f := baseFake()
	f.open = append(f.open, forkPull(8))
	f.files[8] = []string{"README.md"}
	r := newRouter(t, f)
	res, err := r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil || res.Task == nil || res.Task.Ref != "#11" {
		t.Fatalf("fork pull: got %+v, %v; want #11", res, err)
	}

	f = baseFake()
	f.open = append(f.open, samePull(8, "claude/11-x", "alice", 11))
	f.files[8] = []string{"README.md"}
	r = newRouter(t, f)
	res, err = r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil || res.Task == nil || res.Task.Ref != "#12" {
		t.Fatalf("same-repository pull: got %+v, %v; want #12", res, err)
	}
}

// A pull request with no branch is never named as the task's own.
func TestOwnPullsSkipsEmptyBranch(t *testing.T) {
	snap := &snapshot{branch: "main", inFlight: []InFlight{
		{PR: 5, Branch: "", closes: []int{35}, author: "octo"},
		{PR: 6, Branch: "claude/35-x", closes: []int{35}, author: "octo"},
	}}
	got := ownPulls(snap, "#35", "octo/builder-a")
	if want := map[int]string{6: "claude/35-x"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ownPulls = %v, want %v", got, want)
	}
}

// A claim with no holder and one a holder made under the same agent name
// are different claims for files: each blocks the other's files.
func TestExactHoldersForBusyFiles(t *testing.T) {
	a := WithHolder(context.Background(), "token:A")
	for _, tc := range []struct {
		name        string
		leaseHolder string
		caller      context.Context
	}{{"holder caller, holder-less claim", "", a}, {"holder-less caller, holder claim", "token:A", context.Background()}} {
		f := baseFake()
		f.open = nil
		r := newRouter(t, f)
		if _, err := r.Leases.GrantBy("acme/app", "builder-1", tc.leaseHolder, "other", []string{"web/src/settings/**"}, r.mustTTL("acme/app"), now); err != nil {
			t.Fatal(err)
		}
		res, err := r.Claim(tc.caller, "acme/app", "builder-1", "#11", []string{"web/src/settings/page.tsx"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Status == Assigned {
			t.Fatalf("%s: got %+v, want the other claim's files to block it", tc.name, res)
		}
	}
}

// listed reads the repository's own agent accounts (ConfigFor): an account
// another repository adds leaves its pull request blocking the files it
// touches; the repository's own makes it any claimer's own.
func TestClaimOwnPullRepositoryAccount(t *testing.T) {
	f := baseFake()
	f.open = []github.PullRequest{samePull(16, "feature", "helper[bot]", 44)}
	f.files = map[int][]string{16: {"api/i.go"}}
	for _, c := range []struct {
		name   string
		adds   string // the repository that adds helper[bot]
		status string
		own    int
	}{
		{"no repository adds it", "", Conflict, 0},
		{"another repository adds it", "acme/other", Conflict, 0},
		{"the repository adds it", "acme/app", Assigned, 16},
	} {
		r := newRouter(t, f)
		r.ConfigFor = func(repo string) (config.Config, error) {
			cfg := r.Config
			if repo == c.adds {
				cfg.Agents.Authors = append(slices.Clone(cfg.Agents.Authors), "Helper[bot]")
			}
			return cfg, nil
		}
		res, err := r.Claim(context.Background(), "acme/app", "octo/builder-1", "#44", []string{"api/i.go"})
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		if res.Own != nil {
			got = res.Own.Number
		}
		if res.Status != c.status || got != c.own {
			t.Errorf("%s: got %s own #%d (%q), want %s own #%d", c.name, res.Status, got, res.Reason, c.status, c.own)
		}
	}
}

// A task whose own pull request is open isn't taken straight back by
// claim_task right after its claim was given back: the work was just handed
// in, and release_claim said the task stays held (#2258). After the grace,
// claiming it again (to fix review findings or CI) works as before.
func TestClaimOwnPullJustHandedIn(t *testing.T) {
	t.Parallel()
	f := releaseFake()
	f.open = []github.PullRequest{samePull(8, "claude/12-docs", "octo", 12)}
	f.files[8] = []string{"docs/notes.md"}
	r := newRouter(t, f)
	clock := now
	r.Now = func() time.Time { return clock }
	ctx := context.Background()
	paths := []string{"docs/notes.md"}
	res, err := r.Claim(ctx, "acme/app", "octo/builder-1", "#12", paths)
	if err != nil || res.Status != Assigned || res.Lease == nil {
		t.Fatalf("first: %+v, %v", res, err)
	}
	if err := r.Leases.Release(res.Lease.ID); err != nil {
		t.Fatal(err)
	}
	released := clock
	for _, agent := range []string{"octo/builder-1", "octo/builder-2"} {
		clock = released.Add(20 * time.Second)
		res, err = r.Claim(ctx, "acme/app", agent, "#12", paths)
		if err != nil || res.Status != Wait || res.Lease != nil || res.Own == nil || res.Own.Number != 8 ||
			!strings.Contains(res.Reason, "already handed in with pull request #8") ||
			!strings.HasSuffix(res.Reason, "claim it again in about two minutes.") {
			t.Fatalf("%s in the grace: %+v, %v; want a wait naming #8", agent, res, err)
		}
	}
	clock = released.Add(releaseGrace)
	if res, err = r.Claim(ctx, "acme/app", "octo/builder-2", "#12", paths); err != nil || res.Status != Assigned || res.Lease == nil {
		t.Fatalf("after the grace: %+v, %v; want assigned", res, err)
	}
}

func TestNextTaskHoldsUnreadablePaths(t *testing.T) {
	t.Parallel()
	r := newRouter(t, baseFake())
	r.TaskSources = []TaskSource{listSource{name: "github", owns: func(string) bool { return true }, tasks: []Task{
		{Ref: "#7", Number: 7, Title: "x", Paths: []string{"a/x.go"}, PathsUnread: "and their _test.go files"},
	}}}
	res := next(t, r, "builder-1")
	if res.Status == Assigned {
		t.Fatalf("handed out a task with an unreadable Paths line: %+v", res)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Task != "#7" || !strings.HasPrefix(res.Skipped[0].With, "Paths line can't be read: and their _test.go files") {
		t.Fatalf("skipped = %+v", res.Skipped)
	}
}
