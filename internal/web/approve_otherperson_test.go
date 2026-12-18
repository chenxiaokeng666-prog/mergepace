package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

// review.other_person (#481): off, a solo owner's second key counts for
// the work their first key built; on, it doesn't (at approve time, and
// when counting), while another person's key does.
func TestReviewOtherPerson(t *testing.T) {
	t.Parallel()

	srv, app, h := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	var saved []events.Event
	app.TaskClaims = func(context.Context, string, []string) ([]events.Event, error) { return saved, nil }
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	key := func(login string, id int64) (string, agenttoken.Claims) {
		tok, c, err := app.Tokens.MakeBy("acme/app", login, id, now)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.Issued.Add(c, now); err != nil {
			t.Fatal(err)
		}
		return tok, c
	}
	_, builder := key("rev", 5)
	revTok, _ := key("rev", 5)
	leadTok, _ := key("lead", 9)
	octoTok, _ := key("octo", 1)
	ask := func() map[string]any { app.forgetPR("acme/app", 42); _, out := canMerge(t, srv.URL, 42); return out }
	approve := func(tok string) (int, map[string]any) {
		return post(t, srv.URL+"/api/v1/approve", tok, `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"abc123"}`)
	}
	rules := func(on bool) {
		p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent}, Review: mergerule.Review{OtherPerson: on}}
		st := settings.From("acme/app", app.Settings.Base)
		st.Merge, st.UpdatedAt = &p, time.Now()
		if err := app.Settings.Set(st); err != nil {
			t.Fatal(err)
		}
	}
	h.mu.Lock()
	h.body = "Adds the page.\n\nFixes #6"
	h.mu.Unlock()
	// rev's builder key claimed #6, which the pull request fixes.
	app.ClaimEvent("granted", lease.Lease{Repo: "acme/app", Agent: "b1", Task: "#6", Holder: "token:" + builder.Nonce})
	if evs := app.Events.Recent("acme/app", 10); len(evs) == 0 || evs[len(evs)-1].MakerID != 5 || evs[len(evs)-1].Maker != "rev" {
		t.Fatalf("the claim event doesn't name its key's maker: %+v", evs)
	}

	rules(false)
	if code, out := approve(revTok); code != http.StatusOK {
		t.Fatalf("off: rev's second key approving: %d %v", code, out)
	}
	if out := ask(); out["allowed"] != true {
		t.Fatalf("off: rev's second key counts: %v", out)
	}

	rules(true)
	if out := ask(); out["allowed"] != false {
		t.Fatalf("on: rev's approval still counts: %v", out)
	}
	if code, out := approve(revTok); code != http.StatusConflict || !strings.Contains(str(out["error"]), "review.other_person") || !strings.Contains(str(out["error"]), "rev, who built") {
		t.Fatalf("on: rev's second key approving: %d %v", code, out)
	}
	// The server-wide access key has no maker: with the rule on, its approval can't
	// say whose it is, so it neither approves nor counts.
	if code, out := approve("tok"); code != http.StatusConflict || !strings.Contains(str(out["error"]), "can't say whose it is") {
		t.Fatalf("on: server-wide access key approving: %d %v", code, out)
	}
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "rev2", At: time.Now(), TokenNonce: approvals.SharedToken})
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "rev3", At: time.Now(), TokenNonce: "nomaker"})

	if out := ask(); out["allowed"] != false {
		t.Fatalf("on: approvals without a maker count: %v", out)
	}
	if code, out := approve(leadTok); code != http.StatusOK {
		t.Fatalf("on: lead's key approving: %d %v", code, out)
	}
	if out := ask(); out["allowed"] != true {
		t.Fatalf("on: lead's approval counts: %v", out)
	}

	// Without the saved event log (no database), who built it can't be
	// told: nothing is decided, and nothing through Mergepace counts. The
	// answer says waiting won't help (#1991).
	app.TaskClaims = nil
	if out := ask(); out["allowed"] == true || !strings.Contains(str(out["error"])+str(out["why"]), "runs without a database") {
		t.Fatalf("on, no history: %v", out)
	}
	if code, _ := approve(leadTok); code != http.StatusConflict {
		t.Fatalf("on, no history: lead approving: %d", code)
	}

	// Built outside a claim: the pull request's author (octo) built it.
	app.TaskClaims = func(context.Context, string, []string) ([]events.Event, error) { return nil, nil }
	h.mu.Lock()
	h.body = ""
	h.mu.Unlock()
	if code, out := approve(octoTok); code != http.StatusConflict || !strings.Contains(str(out["error"]), "octo, who built") {
		t.Fatalf("on: the author's key approving: %d %v", code, out)
	}
}

// Claims only in the saved event log count too (#481).
func TestReviewOtherPersonReadsTheSavedLog(t *testing.T) {
	t.Parallel()

	srv, app, h := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	var asked []string
	app.TaskClaims = func(_ context.Context, _ string, tasks []string) ([]events.Event, error) {
		asked = tasks
		return []events.Event{{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "b1", Task: "#7", MakerID: 5, Maker: "rev"}}, nil
	}
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	tok, _, _ := listed(t, app)(app.Tokens.MakeBy("acme/app", "rev", 5, time.Now()))
	p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent}, Review: mergerule.Review{OtherPerson: true}}
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.UpdatedAt = &p, time.Now()
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.body = "Closes #7"
	h.mu.Unlock()
	code, out := post(t, srv.URL+"/api/v1/approve", tok, `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"abc123"}`)
	if code != http.StatusConflict || !strings.Contains(str(out["error"]), "review.other_person") {
		t.Fatalf("rev's key approving work rev's key claimed long ago: %d %v", code, out)
	}
	if !slices.Contains(asked, "#7") || !slices.Contains(asked, "claude/x") {
		t.Fatalf("tasks asked for: %v", asked)
	}
}

// otherPersonSite is mergeSite with review.other_person on (#1634) and
// reviewer agents' approvals needed: rev (5) and lead (9) are two people,
// each with a builder key and a reviewer key. Pull request #42 is an
// agent's (branch claude/x) changing web/app.ts, with no task in its text,
// and no saved claim covers it. rules turns the option on or off; claim
// records a claim of rev's builder key held now on paths.
type otherPersonSite struct {
	srv                     *httptest.Server
	app                     *Server
	h                       *prHost
	revBuilder, leadBuilder agenttoken.Claims
	revTok, leadTok         string
}

func newOtherPersonSite(t *testing.T) *otherPersonSite {
	t.Helper()
	srv, app, h := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.TaskClaims = func(context.Context, string, []string) ([]events.Event, error) { return nil, nil }
	app.Events.UseClaims(savedClaims{})
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	key := func(login string, id int64) (string, agenttoken.Claims) {
		tok, c, err := app.Tokens.MakeBy("acme/app", login, id, now)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.Issued.Add(c, now); err != nil {
			t.Fatal(err)
		}
		return tok, c
	}
	o := &otherPersonSite{srv: srv, app: app, h: h}
	_, o.revBuilder = key("rev", 5)
	_, o.leadBuilder = key("lead", 9)
	o.revTok, _ = key("rev", 5)
	o.leadTok, _ = key("lead", 9)
	o.rules(t, true)
	return o
}

func (o *otherPersonSite) rules(t *testing.T, on bool) {
	t.Helper()
	p := mergerule.Policy{Default: mergerule.Outcome{Kind: mergerule.ReviewerAgent}, Review: mergerule.Review{OtherPerson: on}}
	st := settings.From("acme/app", o.app.Settings.Base)
	st.Merge, st.UpdatedAt = &p, time.Now()
	if err := o.app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
}

func (o *otherPersonSite) claim(by agenttoken.Claims, task string, paths ...string) {
	o.app.ClaimEvent("granted", lease.Lease{Repo: "acme/app", Agent: "b-" + by.By, Task: task, Paths: paths, Holder: "token:" + by.Nonce})
}

func (o *otherPersonSite) approve(t *testing.T, tok string) (int, map[string]any) {
	t.Helper()
	return post(t, o.srv.URL+"/api/v1/approve", tok, `{"repo":"acme/app","pr":42,"agent":"reviewer","head":"abc123"}`)
}

func (o *otherPersonSite) ask(t *testing.T) map[string]any {
	t.Helper()
	o.app.forgetPR("acme/app", 42)
	_, out := canMerge(t, o.srv.URL, 42)
	return out
}

func (o *otherPersonSite) set(f func()) {
	o.h.mu.Lock()
	f()
	o.h.mu.Unlock()
	o.app.forgetPR("acme/app", 42)
}

// #1634: with every agent on one shared bot account, rev's builder leaves
// its task out of the branch and the description: its claim on the files
// still makes rev a builder, so rev's reviewer key doesn't count, and
// lead's does.
func TestOtherPersonFindsBuilderByFiles(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	o.claim(o.revBuilder, "#6", "web/")
	if evs := o.app.Events.Recent("acme/app", 1); len(evs) != 1 || evs[0].Paths != "web/" {
		t.Fatalf("the claim event doesn't keep its paths: %+v", evs)
	}
	if code, out := o.approve(t, o.revTok); code != http.StatusConflict || !strings.Contains(str(out["error"]), "rev, who built") {
		t.Fatalf("rev's reviewer key on work rev's builder claimed by files: %d %v", code, out)
	}
	if code, out := o.approve(t, o.leadTok); code != http.StatusOK {
		t.Fatalf("lead's reviewer key: %d %v", code, out)
	}
	if out := o.ask(t); out["allowed"] != true {
		t.Fatalf("lead's approval: %v", out)
	}
	// Approved through rev's key anyway (stored before the claim was seen):
	// it doesn't count.
	o.app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "rev/r2", At: time.Now(), TokenNonce: "other", MakerID: 5})
	var got []string
	b, err := o.app.prBuildersOf(context.Background(), "acme/app", builtFrom{pd: pull42(), files: []string{"web/app.ts"}, agent: true})
	if err != nil || b.unknown {
		t.Fatalf("builders: %+v %v", b, err)
	}
	o.app.mergepaceApprovalsOn(context.Background(), "acme/app", 42, "abc123", &b, everyoneWrites, nil, func(a approvals.Approval) bool {
		got = append(got, a.Agent)
		return false
	})
	if slices.Contains(got, "rev/r2") {
		t.Fatalf("rev's approval handed: %v", got)
	}
}

// #2115: an approval reads the files a pull request changes as the merge
// decision does, at its head and its base commit: a removed file without a
// patch is looked up in the base tree once (when the base has a
// .gitmodules: without one at head or base no tree is read).
func TestOtherPersonReadsChangesAtTheBase(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	o.claim(o.revBuilder, "#6", "web/")
	o.set(func() {
		o.h.files, o.h.tree = `[{"filename":"web/old.png","status":"removed"}]`, `{"tree":[]}`
		o.h.baseTree = `{"tree":[{"path":"web/old.png","type":"blob"}]}`
		o.h.modules = "base"
	})
	if code, out := o.approve(t, o.leadTok); code != http.StatusOK {
		t.Fatalf("lead's reviewer key: %d %v", code, out)
	}
	o.h.mu.Lock()
	reads := o.h.baseTreeReads
	o.h.mu.Unlock()
	if reads != 1 {
		t.Fatalf("%d reads of the base tree, want 1", reads)
	}
}

// pull42 is #42 as prHost gives it: an agent's branch, by octo.
func pull42() github.PullDetail {
	var pd github.PullDetail
	pd.Number, pd.Head.Ref, pd.Head.SHA, pd.Base.Ref, pd.User.Login = 42, "claude/x", "abc123", "main", "octo"
	return pd
}

// #1634: rev's builder names lead's task in the description; rev is still
// a builder (its claim on the files), and so is lead (the task).
func TestOtherPersonNamingAnotherTask(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	o.claim(o.leadBuilder, "#7", "docs/other.md")
	o.claim(o.revBuilder, "#6", "web/app.ts")
	o.set(func() { o.h.body = "Fixes #7" })
	for name, tok := range map[string]string{"rev": o.revTok, "lead": o.leadTok} {
		if code, out := o.approve(t, tok); code != http.StatusConflict || !strings.Contains(str(out["error"]), name+", who built") {
			t.Errorf("%s's reviewer key: %d %v", name, code, out)
		}
	}
}

// #1634: an agent's pull request no claim links to, by text or files:
// who built it can't be told, so no approval through Mergepace counts,
// and approving says what to do instead. With the option off, it counts.
func TestOtherPersonUnlinkedAgentPull(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	o.claim(o.revBuilder, "#6", "docs/") // another file: no link
	code, out := o.approve(t, o.leadTok)
	if code != http.StatusConflict || str(out["error"]) != errUnknownBuilders.msg {
		t.Fatalf("approving an unlinked agent pull request: %d %v", code, out)
	}
	// Approved with the option off: it counts then, and not once it is on.
	o.rules(t, false)
	if code, out := o.approve(t, o.leadTok); code != http.StatusOK {
		t.Fatalf("off: lead's reviewer key: %d %v", code, out)
	}
	if out := o.ask(t); out["allowed"] != true {
		t.Fatalf("off: lead's approval: %v", out)
	}
	o.rules(t, true)
	if out := o.ask(t); out["allowed"] != false {
		t.Fatalf("on: an approval through Mergepace counts on an unlinked agent pull request: %v", out)
	}
	// A person's approval on GitHub still counts.
	o.set(func() { o.h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"lead"}}]` })
	if out := o.ask(t); out["allowed"] != true {
		t.Fatalf("lead's GitHub approval: %v", out)
	}
	o.set(func() { o.h.reviews = `[]` })
	// A pull request GitHub lists only some files of: unknown too.
	o.claim(o.revBuilder, "#8", "web/")
	o.set(func() { o.h.changed = 4000 })
	if code, out := o.approve(t, o.leadTok); code != http.StatusConflict || str(out["error"]) != errUnknownBuilders.msg {
		t.Fatalf("a partial file list: %d %v", code, out)
	}
}

// #1634 (#1658): with the option on, a builder's own GitHub review and
// "Review on" verdict don't count; with it off they do.
func TestOtherPersonBuilderGitHubReview(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	o.claim(o.revBuilder, "#6", "web/app.ts")
	for name, f := range map[string]func(){
		"review": func() {
			o.h.reviews, o.h.comments = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"rev"}}]`, `[]`
		},
		"verdict": func() {
			o.h.reviews, o.h.comments = `[]`, `[{"body":"Review on abc123: Approve","user":{"login":"rev"}}]`
		},
	} {
		o.set(f)
		o.rules(t, true)
		if out := o.ask(t); out["allowed"] != false {
			t.Errorf("on: the builder's own %s counts: %v", name, out)
		}
		o.rules(t, false)
		if out := o.ask(t); out["allowed"] != true {
			t.Errorf("off: the builder's %s doesn't count: %v", name, out)
		}
	}
	// Another person's verdict counts with the option on.
	o.rules(t, true)
	o.set(func() { o.h.comments = `[{"body":"Review on abc123: Approve","user":{"login":"lead"}}]` })
	if out := o.ask(t); out["allowed"] != true {
		t.Fatalf("on: lead's verdict: %v", out)
	}
}

// #1634: when the saved claims can't be read, nothing through Mergepace
// counts and nothing is decided (fail closed).
func TestOtherPersonClaimHistoryUnreadable(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	o.claim(o.revBuilder, "#6", "web/app.ts")
	o.app.Events.UseClaims(savedClaims{err: errors.New("database down")})
	if code, out := o.approve(t, o.leadTok); code != http.StatusConflict || str(out["error"]) != errNoHistory.msg {
		t.Fatalf("approving without the saved claims: %d %v", code, out)
	}
	o.set(func() { o.h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"lead"}}]` })
	if out := o.ask(t); out["allowed"] == true || !strings.Contains(str(out["error"]), "can't read who built") {
		t.Fatalf("deciding without the saved claims: %v", out)
	}
	// No reader at all (a server without a database): nothing decided
	// either, saying that waiting won't help (#1991).
	o.app.Events.UseClaims(nil)
	if _, err := o.app.prBuildersOf(context.Background(), "acme/app", builtFrom{pd: pull42(), files: []string{"web/app.ts"}, agent: true}); !errors.Is(err, errNoDatabase) {
		t.Fatalf("no claim reader: %v", err)
	}
	o.app.TaskClaims = nil
	// With Only another person on, nothing is decided: only the database
	// helps, so a person's approval on GitHub isn't offered (#2181).
	if code, out := o.approve(t, o.leadTok); code != http.StatusConflict || str(out["error"]) != errNoDatabase.msg || strings.Contains(str(out["error"]), "approve on GitHub") {
		t.Fatalf("approving without a database: %d %v", code, out)
	}
}

// #1634: a claim of more than 200 paths keeps "**" and covers every file;
// paths are matched as claims clash (folders, patterns).
func TestClaimPathsCoverage(t *testing.T) {
	t.Parallel()

	many := make([]string, events.MaxClaimPaths+1)
	for i := range many {
		many[i] = fmt.Sprintf("docs/%d.md", i)
	}
	if got := events.ClaimPaths(many); got != events.AllPaths || !events.Covers(got.List(), "web/app.ts") {
		t.Fatalf("a claim of %d paths keeps %q", len(many), got)
	}
	if got := events.ClaimPaths(many[:events.MaxClaimPaths]); got == events.AllPaths || len(got.List()) != events.MaxClaimPaths {
		t.Fatalf("a claim of %d paths keeps %d", events.MaxClaimPaths, len(got.List()))
	}
	for _, c := range []struct {
		paths []string
		file  string
		want  bool
	}{
		{[]string{"web/app.ts"}, "web/app.ts", true},
		{[]string{"web"}, "web/app.ts", true},
		{[]string{"web/"}, "web/app.ts", true},
		{[]string{"web/**"}, "web/a/b.ts", true},
		{[]string{"**/*.ts"}, "web/app.ts", true},
		{[]string{"web/*.go"}, "web/app.ts", false},
		{[]string{"webapp"}, "web/app.ts", false},
		{nil, "web/app.ts", true}, // not known: everything
	} {
		if got := events.Covers(c.paths, c.file); got != c.want {
			t.Errorf("Covers(%q, %q) = %v, want %v", c.paths, c.file, got, c.want)
		}
	}

	// Through the saved log: a claim of 201 other files covers #42's.
	o := newOtherPersonSite(t)
	o.app.Events.UseClaims(savedClaims{list: []events.Event{{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "b1", Task: "#6", MakerID: 5, Maker: "rev", At: time.Now().Add(-time.Hour), Paths: events.PathList(strings.Join(many, "\n"))}}})
	if code, out := o.approve(t, o.revTok); code != http.StatusConflict || !strings.Contains(str(out["error"]), "rev, who built") {
		t.Fatalf("rev's key after a claim of %d paths: %d %v", len(many), code, out)
	}
}

// #1634: only claims active from one claim length (the longest a claim
// may last, #2124) before the pull request was opened count: one that
// ended before doesn't, one that ended after does.
func TestOtherPersonClaimWindow(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	now := time.Now().UTC()
	o.set(func() { o.h.opened = now.Add(-time.Hour).Format(time.RFC3339) })
	length := time.Duration(settings.MaxClaimMinutes) * time.Minute
	ended := func(end time.Duration) []events.Event {
		return []events.Event{
			{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "b1", Task: "#6", MakerID: 5, Maker: "rev", At: now.Add(-end - time.Hour), Paths: "web/app.ts"},
			{Repo: "acme/app", Kind: events.ClaimReleased, Agent: "B1", Task: "#6", At: now.Add(-end)},
		}
	}
	o.app.Events.UseClaims(savedClaims{list: ended(time.Hour + length + time.Minute)})
	if code, out := o.approve(t, o.revTok); code != http.StatusConflict || str(out["error"]) != errUnknownBuilders.msg {
		t.Fatalf("a claim that ended before the window: %d %v (want no link)", code, out)
	}
	o.app.Events.UseClaims(savedClaims{list: ended(time.Hour + length - time.Minute)})
	if code, out := o.approve(t, o.revTok); code != http.StatusConflict || !strings.Contains(str(out["error"]), "rev, who built") {
		t.Fatalf("a claim that ended in the window: %d %v", code, out)
	}
}

// #1634: a claim on the pull request's files through the server-wide
// access key names no one (no maker, no "login/" in its session's name):
// it may be anyone's, so who built the pull request is unknown and no
// approval through Mergepace counts, not even another person's key.
func TestOtherPersonSharedKeyClaimOnFiles(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	o.app.ClaimEvent("granted", lease.Lease{Repo: "acme/app", Agent: "builder-1", Task: "#6", Paths: []string{"web/app.ts"}})
	if code, out := o.approve(t, o.leadTok); code != http.StatusConflict || str(out["error"]) != errUnknownBuilders.msg {
		t.Fatalf("lead's key after a shared-key claim on the files: %d %v", code, out)
	}
	// Linked by its task, the same.
	o2 := newOtherPersonSite(t)
	o2.app.ClaimEvent("granted", lease.Lease{Repo: "acme/app", Agent: "builder-1", Task: "#6", Paths: []string{"docs/"}})
	o2.set(func() { o2.h.body = "Fixes #6" })
	if code, out := o2.approve(t, o2.leadTok); code != http.StatusConflict || str(out["error"]) != errUnknownBuilders.msg {
		t.Fatalf("lead's key after a shared-key claim of its task: %d %v", code, out)
	}
}

// #1634: the cap on saved claims counts only those on the pull request's
// files: many claims on other files don't stop a decision, but more than
// events.MaxClaimsRead on its files do, with their own message.
func TestOtherPersonManyClaims(t *testing.T) {
	t.Parallel()

	at := time.Now().Add(-time.Hour)
	claims := func(n int, path string) []events.Event {
		list := make([]events.Event, n)
		for i := range list {
			list[i] = events.Event{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "lead/b" + fmtInt(i), Task: "#" + fmtInt(1000+i), MakerID: 9, Maker: "lead", At: at, Paths: events.PathList(path)}
		}
		return list
	}
	o := newOtherPersonSite(t)
	list := append(claims(events.MaxClaimsRead+500, "docs/a.md"), events.Event{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "b1", Task: "#6", MakerID: 5, Maker: "rev", At: at, Paths: "web/app.ts"})
	o.app.Events.UseClaims(savedClaims{list: list})
	if code, out := o.approve(t, o.revTok); code != http.StatusConflict || !strings.Contains(str(out["error"]), "rev, who built") {
		t.Fatalf("rev's key among many claims on other files: %d %v", code, out)
	}
	if code, out := o.approve(t, o.leadTok); code != http.StatusOK {
		t.Fatalf("lead's key among many claims on other files: %d %v", code, out)
	}

	o = newOtherPersonSite(t)
	o.app.Events.UseClaims(savedClaims{list: claims(events.MaxClaimsRead+1, "web/")})
	if code, out := o.approve(t, o.revTok); code != http.StatusConflict || str(out["error"]) != errTooManyClaims.msg {
		t.Fatalf("approving with too many claims on the files: %d %v", code, out)
	}
	o.set(func() { o.h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"rev"}}]` })
	if out := o.ask(t); out["allowed"] == true || !strings.Contains(str(out["error"]), "too many claims") {
		t.Fatalf("deciding with too many claims on the files: %v", out)
	}
	// Too many to scan in all: the same.
	o.app.Events.UseClaims(savedClaims{err: events.ErrTooManyClaims})
	if code, out := o.approve(t, o.revTok); code != http.StatusConflict || str(out["error"]) != errTooManyClaims.msg {
		t.Fatalf("approving with too many claims to scan: %d %v", code, out)
	}
}

// everyoneWrites is a writer check (mergepaceApprovalsOn) that says every
// login has write access.
func everyoneWrites(string) (bool, error) { return true, nil }
