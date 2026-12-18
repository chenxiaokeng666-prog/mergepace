package web

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/settings"
)

// #1652: nobody who wrote or committed any commit in the pull request can
// approve it as a person, not only the head's author and committer. A
// writer with no commit in it still counts. Past GitHub's list (250
// commits) no person's approval counts and whoever made a listed commit is
// still left out, trusted accounts included; a commits read that fails fails
// the decision.
func TestFactsCommitPeopleCantApprove(t *testing.T) {
	t.Parallel()
	commit := func(author, committer string) string {
		return `{"sha":"x","author":{"login":"` + author + `"},"committer":{"login":"` + committer + `"}}`
	}
	head := commit("octo", "web-flow")
	var full []string
	for range 250 {
		full = append(full, commit("octo", "web-flow"))
	}
	approves := func(login string) string {
		return `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"` + login + `"}}]`
	}
	verdict := func(login string) string {
		return `[{"body":"Review on abc123: Approve","user":{"login":"` + login + `"}}]`
	}
	for _, c := range []struct {
		name, commits, reviews, comments string
		approvals                        int
		reviewers                        string
		trusted                          string // a trusted reviewer account (merge.reviewers)
		fails                            bool
	}{
		{name: "wrote an earlier commit", commits: "[" + commit("Rev", "web-flow") + "," + head + "]", reviews: approves("rev"), comments: `[]`},
		{name: "only committed an earlier commit", commits: "[" + commit("someone", "rev") + "," + head + "]", reviews: approves("rev"), comments: `[]`},
		{name: "wrote an earlier commit, by comment", commits: "[" + commit("rev", "web-flow") + "," + head + "]", reviews: `[]`, comments: verdict("rev")},
		{name: "an unlinked commit excludes nobody", commits: `[{"sha":"x","author":null,"committer":null},` + head + "]", reviews: approves("rev"), comments: `[]`,
			approvals: 1, reviewers: "rev"},
		{name: "no commit in it", commits: "[" + commit("lead", "web-flow") + "," + head + "]", reviews: approves("rev"), comments: `[]`,
			approvals: 1, reviewers: "rev"},
		{name: "no commit in it, by comment", commits: "[" + commit("lead", "web-flow") + "," + head + "]", reviews: `[]`, comments: verdict("rev"),
			reviewers: "rev"},
		{name: "250 commits", commits: "[" + strings.Join(full, ",") + "]", reviews: approves("rev"), comments: `[]`},
		{name: "250 commits, by comment", commits: "[" + strings.Join(full, ",") + "]", reviews: `[]`, comments: verdict("rev")},
		{name: "250 commits, a trusted bot made a listed one", commits: "[" + strings.Join(append([]string{commit("ci[bot]", "web-flow")}, full[1:]...), ",") + "]",
			reviews: approves("ci[bot]"), comments: `[]`, trusted: "ci[bot]"},
		{name: "trusted bot with no commit in it", commits: "[" + head + "]", reviews: approves("ci[bot]"), comments: `[]`, trusted: "ci[bot]", reviewers: "ci[bot]"},
		// #2046: a trusted account that isn't a bot, with write access, may
		// have made an unlisted commit: it doesn't count past the list.
		{name: "250 commits, a trusted person with no listed commit", commits: "[" + strings.Join(full, ",") + "]",
			reviews: approves("lead"), comments: `[]`, trusted: "lead"},
		{name: "a trusted person with no commit in it", commits: "[" + head + "]", reviews: approves("lead"), comments: `[]`, trusted: "lead", reviewers: "lead"},
		{name: "the commits read fails", commits: "500", reviews: approves("rev"), comments: `[]`, fails: true},
	} {
		_, app, h := mergeSite(t)
		if c.trusted != "" {
			app.Settings.Base.Merge.Reviewers = []string{c.trusted}
		}
		h.mu.Lock()
		h.commits, h.reviews, h.comments = c.commits, c.reviews, c.comments
		h.mu.Unlock()
		f, err := app.prFacts(context.Background(), "acme/app", 42)
		if c.fails {
			if err == nil {
				t.Errorf("%s: no error", c.name)
			}
			continue
		}
		if err != nil || f.Approvals != c.approvals || strings.Join(f.Reviewers, ",") != c.reviewers {
			t.Errorf("%s: Approvals = %d, Reviewers = %v (%v), want %d and %q", c.name, f.Approvals, f.Reviewers, err, c.approvals, c.reviewers)
		}
	}
}

// #2287: whoever wrote or committed any commit in the pull request is left
// out by account ID too, not only by login: a renamed account that made an
// earlier commit (under its old login) still can't approve, whether the ID
// is the review's own or the write-access lookup's. The login match stays,
// a commit linked to no account excludes nobody, and the kept read of the
// commits keeps the IDs.
func TestCommitPeopleLeftOutByID(t *testing.T) {
	t.Parallel()
	head := `{"sha":"x","author":{"login":"octo","id":4},"committer":{"login":"web-flow","id":3}}`
	commit := func(login string, id int) string {
		return fmt.Sprintf(`[{"sha":"y","author":{"login":%q,"id":%d},"committer":{"login":"web-flow","id":3}},%s]`, login, id, head)
	}
	approves := func(login string, id int) string {
		return fmt.Sprintf(`[{"state":"APPROVED","commit_id":"abc123","user":{"login":%q,"id":%d}}]`, login, id)
	}
	verdict := `[{"body":"Review on abc123: Approve","user":{"login":"rev"}}]`
	for _, c := range []struct {
		name, commits, reviews, comments string
		reviewers                        string
	}{
		{"renamed: the lookup's ID", commit("old-rev", 5), approves("rev", 0), `[]`, ""},
		{"renamed: the review's own ID", commit("old-lead", 6), approves("lead", 6), `[]`, ""},
		{"renamed: a verdict, by the lookup's ID", commit("old-rev", 5), `[]`, verdict, ""},
		{"same login, another ID", commit("rev", 77), approves("rev", 0), `[]`, ""},
		{"another person", commit("someone", 7), approves("rev", 0), `[]`, "rev"},
		{"an unlinked commit", `[{"sha":"y","author":null,"committer":null},` + head + `]`, approves("rev", 0), `[]`, "rev"},
	} {
		_, app, h := mergeSite(t)
		h.mu.Lock()
		h.perm, h.commits, h.reviews, h.comments = "write", c.commits, c.reviews, c.comments
		h.mu.Unlock()
		f, err := app.prFacts(context.Background(), "acme/app", 42)
		if err != nil || strings.Join(f.Reviewers, ",") != c.reviewers {
			t.Errorf("%s: Reviewers = %v (%v), want %q", c.name, f.Reviewers, err, c.reviewers)
		}
	}

	// The kept read (reused by the next decisions, #2046) has the IDs, so
	// a rename while it is kept is still matched by ID.
	_, app, h := mergeSite(t)
	h.mu.Lock()
	h.perm, h.commits, h.reviews, h.comments = "write", commit("old-rev", 5), approves("rev", 0), `[]`
	h.mu.Unlock()
	if _, err := app.decideMerge(context.Background(), "acme/app", 42); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	e := app.merges["acme/app#42"+peopleKey]
	app.mu.Unlock()
	if e == nil || e.people == nil || !slices.Contains(e.people.people, github.CommitPerson{Login: "old-rev", ID: 5}) {
		t.Fatalf("kept read %+v, want old-rev with ID 5", e)
	}
}

// #2046: who made the commits is read once per head and base, kept beside
// the decisions: a dropped decision reuses it; another base branch, or one
// older than commitPeopleFor, reads it again.
func TestCommitPeopleKeptPerHead(t *testing.T) {
	t.Parallel()

	_, app, h := mergeSite(t)
	var mu sync.Mutex
	now := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	later := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"lead"},"submitted_at":"2026-11-01T11:00:00Z"}]`
	reads := func(step string, want int) {
		t.Helper()
		app.forgetPR("acme/app", 42)
		if _, err := app.decideMerge(context.Background(), "acme/app", 42); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.commitReads != want {
			t.Errorf("%s: commits read %d times, want %d", step, h.commitReads, want)
		}
	}
	reads("first", 1)
	later(time.Minute)
	reads("again", 1)
	// The kept read is for another head, another base commit or another
	// repository under the same name (#2326): read again each time.
	kept := func(step string, change func(e *mergeEntry), want int) {
		t.Helper()
		app.mu.Lock()
		e := app.merges["acme/app#42"+peopleKey]
		if e == nil || e.people == nil {
			app.mu.Unlock()
			t.Fatalf("%s: no kept read", step)
		}
		p := *e.people
		c := &mergeEntry{at: e.at, repoID: e.repoID, people: &p, done: e.done}
		change(c)
		app.merges["acme/app#42"+peopleKey] = c
		app.mu.Unlock()
		reads(step, want)
	}
	kept("another head", func(e *mergeEntry) { e.people.head = "old123" }, 2)
	kept("the base moved", func(e *mergeEntry) { e.people.baseSHA = "oldbase" }, 3)
	kept("another repository", func(e *mergeEntry) { e.repoID = "other" }, 4)
	h.mu.Lock()
	h.base = "release"
	h.mu.Unlock()
	reads("another base branch", 5)
	later(commitPeopleFor)
	reads("as old as a kept read", 6)
}

// #2326, #5394: the kept read of who made the commits is bounded with the
// decisions: once Server.merges is full (mergeCacheMax), the biggest
// organization gives up its oldest entry, not the whole cache.
func TestCommitPeopleEvictedAtCap(t *testing.T) {
	t.Parallel()

	_, app, h := mergeSite(t)
	h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"lead"},"submitted_at":"2026-11-01T11:00:00Z"}]`
	app.forgetPR("acme/app", 42)
	if _, err := app.decideMerge(context.Background(), "acme/app", 42); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	done := make(chan struct{})
	close(done)
	for i := len(app.merges); i < mergeCacheMax; i++ {
		app.merges[fmt.Sprintf("acme/other#%d", i)] = &mergeEntry{at: app.Now().Add(time.Minute), done: done}
	}
	app.mu.Unlock()
	app.forgetPR("acme/app", 42)
	if _, err := app.decideMerge(context.Background(), "acme/app", 42); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	n := len(app.merges)
	_, other := app.merges[fmt.Sprintf("acme/other#%d", mergeCacheMax-1)]
	app.mu.Unlock()
	if n > mergeCacheMax || !other {
		t.Fatalf("%d decisions kept (max %d), later entry kept: %v", n, mergeCacheMax, other)
	}
}

// #2046: on a pull request of 250 commits or more no person's request for
// changes counts in Facts.ChangesAsked (nobody can be told apart from who
// made a commit), but the reading can't say nothing is asked: the
// dispatcher's hold stays (changesKnown false).
func TestFactsTooManyCommitsKeepHold(t *testing.T) {
	t.Parallel()
	var full []string
	for range 250 {
		full = append(full, `{"sha":"x","author":{"login":"octo"},"committer":{"login":"web-flow"}}`)
	}
	_, app, h := mergeSite(t)
	h.mu.Lock()
	h.commits = "[" + strings.Join(full, ",") + "]"
	h.reviews = `[{"state":"CHANGES_REQUESTED","commit_id":"abc123","user":{"login":"rev"},"author_association":"MEMBER","submitted_at":"2026-11-01T10:00:00Z"}]`
	h.mu.Unlock()
	f, _, who, err := app.prFactsListed(context.Background(), "acme/app", 42)
	if err != nil {
		t.Fatal(err)
	}
	if f.ChangesAsked || who.changesKnown {
		t.Fatalf("ChangesAsked %v, changesKnown %v; want both false", f.ChangesAsked, who.changesKnown)
	}
}

// #2326: on a pull request of 250 commits or more a trusted reviewer account
// that isn't a bot counts for nothing on its own (it may have made an
// unlisted commit); a trusted bot still counts.
func TestFactsTooManyCommitsTrustedAccount(t *testing.T) {
	t.Parallel()
	var full []string
	for range 250 {
		full = append(full, `{"sha":"x","author":{"login":"octo"},"committer":{"login":"web-flow"}}`)
	}
	for _, c := range []struct {
		login string
		want  []string
	}{
		{"rev", nil},
		{"coderabbitai[bot]", []string{"coderabbitai[bot]"}},
	} {
		_, app, h := mergeSite(t)
		cfg := app.Settings.Base
		cfg.Merge.Reviewers = []string{c.login}
		app.Settings = &settings.Store{Base: cfg}
		h.mu.Lock()
		h.commits = "[" + strings.Join(full, ",") + "]"
		h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"` + c.login + `"},"author_association":"MEMBER","submitted_at":"2026-11-01T10:00:00Z"}]`
		h.mu.Unlock()
		f, _, _, err := app.prFactsListed(context.Background(), "acme/app", 42)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(f.Reviewers, c.want) {
			t.Errorf("%s alone: reviewers %v, want %v", c.login, f.Reviewers, c.want)
		}
	}
}

// #2326 item 10: someone who made an earlier commit is read the same way
// whether or not an unrelated review is there: GitHub shows them as an
// outsider, so their approving verdict comment is skipped (as the
// dispatcher skips it) and a writer's older request for changes still
// counts. Before, an unrelated review made their approval hide it.
func TestFactsCommitPersonVerdictSameWithOrWithoutReview(t *testing.T) {
	t.Parallel()
	for _, reviews := range []string{
		`[]`,
		`[{"state":"APPROVED","commit_id":"old123","user":{"login":"someone"},"author_association":"MEMBER","submitted_at":"2026-11-01T09:00:00Z"}]`,
	} {
		_, app, h := mergeSite(t)
		h.mu.Lock()
		h.commits = `[{"sha":"c1","author":{"login":"lead"},"committer":{"login":"web-flow"}},{"sha":"abc123","author":{"login":"octo"},"committer":{"login":"web-flow"}}]`
		h.reviews = reviews
		h.comments = `[{"body":"Review on abc123: Request changes","user":{"login":"rev"},"author_association":"MEMBER","created_at":"2026-11-01T10:00:00Z","updated_at":"2026-11-01T10:00:00Z"},
			{"body":"Review on abc123: Approve","user":{"login":"lead"},"author_association":"NONE","created_at":"2026-11-01T11:00:00Z","updated_at":"2026-11-01T11:00:00Z"}]`
		h.mu.Unlock()
		f, _, _, err := app.prFactsListed(context.Background(), "acme/app", 42)
		if err != nil {
			t.Fatal(err)
		}
		if !f.ChangesAsked {
			t.Fatalf("reviews %s: ChangesAsked false, want rev's request to count", reviews)
		}
	}
}

// #2046: a status from anyone who wrote or committed any commit of the pull
// request, not only its head, doesn't make CI green: a failure they
// overwrite stays failing. Past GitHub's list (250 commits) the people of
// the listed commits are still left out; a commits read that fails fails
// the decision before CI (fail closed). Read even with no review at all.
func TestFactsCommitPeopleStatusesDontCount(t *testing.T) {
	t.Parallel()
	commit := func(author, committer string) string {
		return `{"sha":"x","author":{"login":"` + author + `"},"committer":{"login":"` + committer + `"}}`
	}
	head := commit("octo", "web-flow")
	full := []string{commit("early", "web-flow")}
	for range 249 {
		full = append(full, head)
	}
	statuses := func(by string) string {
		return `[{"context":"other-ci","state":"success","created_at":"2026-11-13T10:00:00Z","creator":{"login":"` + by + `"}},
			{"context":"other-ci","state":"failure","created_at":"2026-11-13T09:00:00Z","creator":{"login":"other-ci[bot]"}}]`
	}
	for _, c := range []struct {
		name, commits, by, ci string
		fails                 bool
	}{
		{name: "wrote an earlier commit", commits: "[" + commit("Early", "web-flow") + "," + head + "]", by: "early", ci: github.ChecksFailing},
		{name: "only committed an earlier commit", commits: "[" + commit("someone", "early") + "," + head + "]", by: "early", ci: github.ChecksFailing},
		{name: "250 commits, made a listed one", commits: "[" + strings.Join(full, ",") + "]", by: "early", ci: github.ChecksFailing},
		{name: "made no commit", commits: "[" + commit("lead", "web-flow") + "," + head + "]", by: "early", ci: github.ChecksPassing},
		{name: "the commits read fails", commits: "500", by: "early", fails: true},
	} {
		_, app, h := mergeSite(t)
		h.mu.Lock()
		h.commits, h.reviews, h.comments = c.commits, `[]`, `[]`
		h.statuses, h.statusList = `{"state":"success","total_count":2}`, statuses(c.by)
		h.mu.Unlock()
		f, err := app.prFacts(context.Background(), "acme/app", 42)
		if c.fails {
			if err == nil {
				t.Errorf("%s: no error", c.name)
			}
			continue
		}
		if err != nil || f.CIState != c.ci {
			t.Errorf("%s: CI %q (%v), want %q", c.name, f.CIState, err, c.ci)
		}
	}
}

// #2326 item 8: a merge decision keeps who made every commit of the pull
// request (mergeAnswer.people), not only the head's, so ciStillFailing
// leaves an earlier commit's author out of the statuses it trusts. Also on
// a list of 250 commits or more (the people of the commits listed), and
// when the next decision reuses the kept read.
func TestDecisionKeepsEveryCommitsPeople(t *testing.T) {
	t.Parallel()
	var full []string
	for range 249 {
		full = append(full, `{"sha":"x","author":{"login":"octo"},"committer":{"login":"web-flow"}}`)
	}
	full = append(full, `{"sha":"abc123","author":{"login":"Fay"},"committer":{"login":"web-flow"}}`)
	for _, c := range []struct {
		name, commits string
	}{
		{"short list", `[{"sha":"c1","author":{"login":"Fay"},"committer":{"login":"web-flow"}},{"sha":"abc123","author":{"login":"octo"},"committer":{"login":"web-flow"}}]`},
		{"full list", "[" + strings.Join(full, ",") + "]"},
	} {
		_, app, h := mergeSite(t)
		h.mu.Lock()
		h.commits = c.commits
		h.mu.Unlock()
		for _, step := range []string{"first", "kept read"} {
			app.forgetPR("acme/app", 42)
			ans, err := app.decideMerge(context.Background(), "acme/app", 42)
			if err != nil {
				t.Fatalf("%s, %s: %v", c.name, step, err)
			}
			if !slices.Contains(ans.people, "fay") || !slices.Contains(ans.people, "octo") {
				t.Errorf("%s, %s: people %v, want fay (an earlier commit's author) and octo", c.name, step, ans.people)
			}
		}
	}
}
