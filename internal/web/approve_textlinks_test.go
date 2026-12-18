package web

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/settings"
)

// #1990: an agent's pull request naming another person's claimed task
// whose claim covers none of its files isn't linked by that text: who
// built it can't be told, so no approval through Mergepace counts. One
// whose claim covers a file is linked as before.
func TestOtherPersonTextLinkNeedsFiles(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	o.claim(o.leadBuilder, "#7", "docs/other.md")
	o.set(func() { o.h.body = "Fixes #7" })
	if code, out := o.approve(t, o.revTok); code != http.StatusConflict || str(out["error"]) != errUnknownBuilders.msg {
		t.Fatalf("naming a task whose claim covers none of its files: %d %v", code, out)
	}
	b, err := o.app.prBuildersOf(context.Background(), "acme/app", builtFrom{pd: pullBody("Fixes #7"), files: []string{"web/app.ts"}, agent: true})
	if err != nil || !b.unknown || !b.logins["lead"] {
		t.Fatalf("builders naming an uncovering task: %+v %v", b, err)
	}
	// Its claim covers a file: linked, and lead stays a builder.
	o.claim(o.leadBuilder, "#9", "web/app.ts")
	b, err = o.app.prBuildersOf(context.Background(), "acme/app", builtFrom{pd: pullBody("Fixes #9"), files: []string{"web/app.ts"}, agent: true})
	if err != nil || b.unknown || !b.logins["lead"] {
		t.Fatalf("builders naming a covering task: %+v %v", b, err)
	}
}

// #1991: the text path end to end: a covering claim of the task a pull
// request names that ended long before it was opened, outside the window
// the claims on its files are read from, links it by its text alone; one
// covering none of its files doesn't.
func TestOtherPersonTextLinkOutsideWindow(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	now := time.Now()
	old := now.Add(-72 * time.Hour)
	for task, paths := range map[string]events.PathList{"#11": "web/app.ts", "#12": "docs/"} {
		o.app.Events.Add(events.Event{At: old, Repo: "acme/app", Kind: events.ClaimGranted, Agent: "b-old", Task: task, Paths: paths, MakerID: 21, Maker: "olddev"})
		o.app.Events.Add(events.Event{At: old.Add(time.Minute), Repo: "acme/app", Kind: events.ClaimReleased, Agent: "b-old", Task: task})
	}
	from := func(body string) builtFrom {
		pd := pullBody(body)
		pd.CreatedAt = now.Add(-time.Hour)
		return builtFrom{pd: pd, files: []string{"web/app.ts"}, agent: true, claimFor: time.Hour}
	}
	files := builders{ids: map[int64]bool{}, logins: map[string]bool{}}
	if linked, err := o.app.fileBuilders(context.Background(), "acme/app", from("Fixes #11"), &files); err != nil || linked || files.ids[21] {
		t.Fatalf("the files find a claim outside their window: %v %+v %v", linked, files, err)
	}
	b, err := o.app.prBuildersOf(context.Background(), "acme/app", from("Fixes #11"))
	if err != nil || b.unknown || !b.ids[21] || !b.logins["olddev"] {
		t.Fatalf("builders naming a covering task outside the files' window: %+v %v", b, err)
	}
	b, err = o.app.prBuildersOf(context.Background(), "acme/app", from("Fixes #12"))
	if err != nil || !b.unknown || !b.ids[21] {
		t.Fatalf("builders naming an uncovering task outside the files' window: %+v %v", b, err)
	}
	// Through the API: the builder's text link holds, so another person's
	// key counts while the pull request's text names the task.
	o.set(func() { o.h.body, o.h.opened = "Fixes #11", now.Add(-time.Hour).UTC().Format(time.RFC3339) })
	if code, out := o.approve(t, o.revTok); code != http.StatusOK {
		t.Fatalf("another person's key on a pull request its text links: %d %v", code, out)
	}
}

// #1991: the claims on a pull request's files are read from one claim
// length before it was opened (its created_at), not from a list of open
// pull requests or a fixed 30 days. The length is the longest a claim may
// last, or the one in force if longer (#2124): a claim length shortened
// after the pull request was opened doesn't hide a claim that ended in
// between.
func TestFileBuildersFromOpened(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	now := time.Now()
	longest := time.Duration(settings.MaxClaimMinutes) * time.Minute
	ended := now.Add(-longest - 6*time.Hour)
	o.app.Events.Add(events.Event{At: ended.Add(-time.Minute), Repo: "acme/app", Kind: events.ClaimGranted, Agent: "b-x", Task: "#3", Paths: "web/", MakerID: 31, Maker: "dev"})
	o.app.Events.Add(events.Event{At: ended, Repo: "acme/app", Kind: events.ClaimReleased, Agent: "b-x", Task: "#3"})
	for _, c := range []struct {
		name     string
		opened   time.Time
		claimFor time.Duration
		found    bool
	}{
		{"opened after the claim ended, more than the longest claim", now.Add(-time.Hour), time.Hour, false},
		{"opened within a claim length of its end", ended.Add(30 * time.Minute), time.Hour, true},
		{"opened past today's length, within the longest", ended.Add(3 * time.Hour), time.Hour, true},
		{"a longer length in force", now.Add(-time.Hour), 2 * longest, true},
		{"opened before the claim", ended.Add(-2 * time.Hour), time.Hour, true},
		{"not known: every claim is read", time.Time{}, time.Hour, true},
		{"later than now: from now", now.Add(time.Hour), time.Hour, false},
	} {
		pd := pull42()
		pd.CreatedAt = c.opened
		b := builders{ids: map[int64]bool{}, logins: map[string]bool{}}
		linked, err := o.app.fileBuilders(context.Background(), "acme/app", builtFrom{pd: pd, files: []string{"web/app.ts"}, claimFor: c.claimFor}, &b)
		if err != nil || linked != c.found || b.ids[31] != c.found {
			t.Errorf("%s: linked %v, builders %+v, err %v; want found %v", c.name, linked, b, err, c.found)
		}
	}
}

// pullBody is pull42 with body as its description.
func pullBody(body string) github.PullDetail {
	pd := pull42()
	pd.Body = body
	return pd
}

// #1990: a text claim links only with known paths that cover a file.
func TestTextLinks(t *testing.T) {
	t.Parallel()

	files := []string{"web/app.ts"}
	for _, c := range []struct {
		paths events.PathList
		want  bool
	}{
		{"", false}, // read back without its paths
		{"docs/", false},
		{"web/", true},
		{events.AllPaths, true},
	} {
		if got := textLinks([]events.Event{{Kind: events.ClaimGranted, Task: "#7", Paths: c.paths}}, files); got != c.want {
			t.Errorf("paths %q: linked %v, want %v", c.paths, got, c.want)
		}
	}
	if textLinks(nil, files) {
		t.Error("no claims: linked")
	}
}

// #1990: on a partial file list, the makers of the claims on the files
// GitHub did list are builders too; who built it stays unknown.
func TestOtherPersonPartialFilesKeepsBuilders(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	o.claim(o.revBuilder, "#6", "web/")
	b, err := o.app.prBuildersOf(context.Background(), "acme/app", builtFrom{pd: pull42(), files: []string{"web/app.ts"}, partial: true, agent: true})
	if err != nil || !b.unknown || !b.logins["rev"] || !b.ids[5] {
		t.Fatalf("builders on a partial file list: %+v %v", b, err)
	}
	// The claims can't be read, or there is no database: nothing is
	// decided (#2124), as with a full file list, rather than builders
	// unknown, which would let a builder's own GitHub review count.
	o.app.Events.UseClaims(savedClaims{err: errors.New("database down")})
	if _, err = o.app.prBuildersOf(context.Background(), "acme/app", builtFrom{pd: pull42(), files: []string{"web/app.ts"}, partial: true, agent: true}); err != errNoHistory {
		t.Fatalf("partial, claims unreadable: %v, want errNoHistory", err)
	}
	o.app.Events.UseClaims(nil)
	if _, err = o.app.prBuildersOf(context.Background(), "acme/app", builtFrom{pd: pull42(), files: []string{"web/app.ts"}, partial: true, agent: true}); err != errNoDatabase {
		t.Fatalf("partial, no database: %v, want errNoDatabase", err)
	}
}

// #2124: with GitHub listing only some files and the claims unreadable, a
// builder's own GitHub approval doesn't merge it: nothing is decided, and
// can_merge says why.
func TestOtherPersonPartialFilesUnreadableDecidesNothing(t *testing.T) {
	t.Parallel()

	o := newOtherPersonSite(t)
	o.claim(o.revBuilder, "#6", "web/")
	o.set(func() {
		o.h.changed = 4000
		o.h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"lead"}}]`
	})
	if out := o.ask(t); out["allowed"] != true {
		t.Fatalf("partial, claims readable: lead's GitHub approval: %v", out)
	}
	o.app.Events.UseClaims(savedClaims{err: errors.New("database down")})
	if out := o.ask(t); out["allowed"] == true || !strings.Contains(str(out["error"]), "can't read who built") {
		t.Fatalf("partial, claims unreadable: %v", out)
	}
	o.app.Events.UseClaims(nil)
	if out := o.ask(t); out["allowed"] == true || str(out["error"]) != "Not decided: "+errNoDatabase.msg {
		t.Fatalf("partial, no database: %v", out)
	}
}

// #2124: with no claim reader (a server without a database), claimedIn and
// keyClaimedIn say so (errNoDatabase, which says what to do), apart from a
// read that failed (errNoHistory).
func TestClaimedInNoDatabase(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.AgentClaimed, app.KeyClaimed = nil, nil
	if claimed, err := app.claimedIn(context.Background(), "acme/app", "reviewer"); claimed || err != errNoDatabase {
		t.Errorf("claimedIn without a database: %v %v", claimed, err)
	}
	if claimed, err := app.keyClaimedIn(context.Background(), "acme/app", "n1"); claimed || err != errNoDatabase {
		t.Errorf("keyClaimedIn without a database: %v %v", claimed, err)
	}
	down := errors.New("db down")
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, down }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, down }
	if _, err := app.claimedIn(context.Background(), "acme/app", "reviewer"); err != errNoHistory {
		t.Errorf("claimedIn, read failed: %v", err)
	}
	if _, err := app.keyClaimedIn(context.Background(), "acme/app", "n1"); err != errNoHistory {
		t.Errorf("keyClaimedIn, read failed: %v", err)
	}
	// A claim held now still answers without the database.
	app.Events.Add(events.Event{At: time.Now(), Repo: "acme/app", Kind: events.ClaimGranted, Agent: "reviewer", Task: "#1"})
	app.AgentClaimed = nil
	if claimed, err := app.claimedIn(context.Background(), "acme/app", "reviewer"); !claimed || err != nil {
		t.Errorf("claimedIn, recent claim: %v %v", claimed, err)
	}
}

// #2042: a base-change refusal covers a later approval only by the same
// run (exact name, case folded) through the same account; a refusal whose
// record left the events kept longer is recorded again, so the run can
// still approve after it; and a base name too long for the event's Detail
// still matches.
func TestBaseChangeRefusalCovers(t *testing.T) {
	t.Parallel()

	changed := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	const again = "Review it again against "
	type site struct {
		app     *Server
		h       *prHost
		now     *time.Time
		approve func(ctx context.Context, name string) error
	}
	newSite := func(t *testing.T, base string) site {
		_, app, h := mergeSite(t)
		app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
		app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
		now := changed.Add(time.Minute)
		app.Now = func() time.Time { return now }
		h.mu.Lock()
		h.base = base
		h.timeline = `[{"event":"base_ref_changed","created_at":"` + changed.Format(time.RFC3339) + `"}]`
		h.mu.Unlock()
		return site{app: app, h: h, now: &now, approve: func(ctx context.Context, name string) error {
			_, err := app.approve(ctx, "acme/app", 42, name, "abc123")
			return err
		}}
	}
	refused := func(t *testing.T, what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), again) {
			t.Fatalf("%s: %v, want refused", what, err)
		}
	}
	rev, lead := connectorCtx("rev", 7), connectorCtx("lead", 9)

	t.Run("another account with the same name", func(t *testing.T) {
		t.Parallel()
		s := newSite(t, "")
		refused(t, "first approval", s.approve(rev, "reviewer-manual"))
		refused(t, "the same name through another account", s.approve(lead, "reviewer-manual"))
		if err := s.approve(rev, "reviewer-manual"); err != nil {
			t.Fatalf("the refused run approving again: %v", err)
		}
	})
	t.Run("a bare name doesn't cover the owner's", func(t *testing.T) {
		t.Parallel()
		s := newSite(t, "")
		refused(t, "first approval", s.approve(rev, "r1"))
		refused(t, "rev/r1 after r1 was told", s.approve(rev, "rev/r1"))
		if err := s.approve(rev, "R1"); err != nil {
			t.Fatalf("r1 approving again (case folded): %v", err)
		}
	})
	t.Run("refusal pushed out", func(t *testing.T) {
		t.Parallel()
		s := newSite(t, "")
		refused(t, "first approval", s.approve(rev, "rev/r1"))
		*s.now = s.now.Add(5 * time.Hour)
		for i := range events.KeepLongerPerRepo + 60 {
			s.app.Events.Add(events.Event{At: s.now.Add(time.Duration(i) * time.Second), Repo: "acme/app", Kind: events.Review, PR: 99, Detail: "x"})
		}
		*s.now = s.now.Add(time.Hour)
		refused(t, "after the refusal left the events kept longer", s.approve(rev, "rev/r1"))
		if err := s.approve(rev, "rev/r1"); err != nil {
			t.Fatalf("approving after being told again: %v", err)
		}
	})
	// 260 bytes with a full 40-character SHA would do; the fake's head is
	// "abc123", so the name is longer to reach the event log's 300 bytes.
	t.Run("a base name too long for the event's Detail", func(t *testing.T) {
		t.Parallel()
		long := strings.Repeat("b", 290)
		s := newSite(t, long)
		refused(t, "first approval", s.approve(rev, "rev/r1"))
		if err := s.approve(rev, "rev/r1"); err != nil {
			t.Fatalf("approving again on a long base: %v", err)
		}
		if got := s.app.Approvals.For("acme/app", 42, "abc123"); len(got) != 1 || got[0].Base != long {
			t.Fatalf("saved %+v, want one on the long base", got)
		}
	})
}

// #1841 item 6: a base-change refusal told through one binding (a start
// key's run) doesn't cover another binding that carries the same start ID
// (a connector session of the same account): that one is told again.
func TestBaseChangeRefusalCoversOnlyItsBinding(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	last := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	const agent = "reviewer-s-00000000a1"
	startKey := binding{nonce: "sk-1", start: "s-00000000a1"}
	connector := binding{maker: 7, connector: true, login: "rev"}
	app.recordBaseChangeRefused("acme/app", 42, "abc123", "main", agent, startKey, last, true)
	if got := app.toldBaseChanged("acme/app", 42, "abc123", "main", agent, startKey); !got.Equal(last) {
		t.Fatalf("the start key's run: covered %v, want %v", got, last)
	}
	if got := app.toldBaseChanged("acme/app", 42, "abc123", "main", agent, connector); !got.IsZero() {
		t.Fatalf("a connector session with the same start ID: covered %v, want nothing", got)
	}
	if got := app.toldBaseChanged("acme/app", 42, "abc123", "main", "rev/"+agent, connector); !got.IsZero() {
		t.Fatalf("a connector session named after the start: covered %v, want nothing", got)
	}
}

// #2042: a base-change refusal's Detail keeps the time before the base, and
// a base too long for the event log is kept as its hash, never cut.
func TestBaseRefusedName(t *testing.T) {
	t.Parallel()

	head := strings.Repeat("a", 40)
	if got := baseRefusedName(head, "main"); got != "main" {
		t.Fatalf("short base: %q", got)
	}
	long := strings.Repeat("b", 260)
	got := baseRefusedName(head, long)
	if !strings.HasPrefix(got, "sha256:") || got == baseRefusedName(head, long[:259]+"c") {
		t.Fatalf("long base: %q", got)
	}
	if d := baseRefusedPrefix + head + " 1799999999 " + got; len(d) > 300 {
		t.Fatalf("detail is %d bytes, over the 300 the event log keeps", len(d))
	}
}

// #2067: a start counts for an approval's base-change check only through
// the binding it was made for: a start key's own start, the worker key it
// was answered to, or its owner's account; anything else, or an owner that
// can't be read, doesn't (and is logged, without the key).
func TestStartIsBinding(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	var logs bytes.Buffer
	var mu sync.Mutex
	app.Log = slog.New(slog.NewTextHandler(lockedWriter{&mu, &logs}, nil))
	st := launcher.Start{ID: "s-00000000a1", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, PR: 42,
		Holder: "worker-nonce", MCPLogin: "rev", MCPID: 7}
	oldStart := st
	oldStart.MCPID = 0 // saved before account IDs were kept
	gone := st
	gone.MCPLogin, gone.MCPID = "", 0 // its launcher was removed
	// #2076: started through start_info by one connector session, or by
	// the worker key it was answered to.
	boundAccount := st
	boundAccount.BoundTo = lease.AccountHolder(7)
	boundWorker := st
	boundWorker.BoundTo = "token:worker-nonce"
	boundOdd := st
	boundOdd.BoundTo = "something else" // can't be compared to any holder
	ctx := context.Background()
	for _, c := range []struct {
		name string
		st   launcher.Start
		b    binding
		want bool
	}{
		{"a start key's own start", st, binding{nonce: "worker-nonce", start: "S-00000000A1"}, true},
		{"a start key of another start, on the same worker key", st, binding{nonce: "worker-nonce", worker: true, start: "s-00000000a2", maker: 7}, false},
		{"the worker key it was answered to", st, binding{nonce: "worker-nonce", worker: true}, true},
		{"another worker key", st, binding{nonce: "other", worker: true}, false},
		{"an access key whose nonce is the holder", st, binding{nonce: "worker-nonce"}, false},
		{"its owner's account", st, binding{maker: 7, connector: true, login: "rev"}, true},
		{"another account with its login", st, binding{maker: 9, connector: true, login: "rev"}, false},
		{"a start kept with a login only", oldStart, binding{maker: 9, connector: true, login: "REV"}, true},
		{"the server-wide key", st, binding{nonce: approvals.SharedToken}, false},
		{"an owner that can't be read", gone, binding{maker: 7, connector: true, login: "rev"}, false},
		{"bound: the connector session that took it", boundAccount, binding{maker: 7, connector: true, login: "rev"}, true},
		{"bound: its own start key", boundAccount, binding{nonce: "worker-nonce", start: "s-00000000a1"}, true},
		{"bound: the worker key it was answered to", boundAccount, binding{nonce: "worker-nonce", worker: true}, false},
		{"bound: an access key of the same account", boundAccount, binding{nonce: "key-of-7", maker: 7, login: "rev"}, false},
		{"bound: another connector account", boundAccount, binding{maker: 9, connector: true, login: "rev"}, false},
		{"bound: the server-wide key", boundAccount, binding{nonce: approvals.SharedToken}, false},
		{"bound to a worker: that worker key", boundWorker, binding{nonce: "worker-nonce", worker: true}, true},
		{"bound to a worker: the same account's connector session", boundWorker, binding{maker: 7, connector: true, login: "rev"}, false},
		{"bound to a worker: another worker key", boundWorker, binding{nonce: "other", worker: true}, false},
		{"bound to something not comparable: the owner", boundOdd, binding{maker: 7, connector: true, login: "rev"}, false},
		{"bound to something not comparable: the worker key", boundOdd, binding{nonce: "worker-nonce", worker: true}, false},
		{"bound to something not comparable: its own start key", boundOdd, binding{nonce: "worker-nonce", start: "s-00000000a1"}, true},
	} {
		if got := app.startIsBinding(ctx, "acme/app", c.st, c.b); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	mu.Lock()
	out := logs.String()
	mu.Unlock()
	if !strings.Contains(out, "couldn't read whose start an approval names") || !strings.Contains(out, "start=s-00000000a1") {
		t.Fatalf("an unreadable owner wasn't logged: %q", out)
	}
	if strings.Contains(out, "worker-nonce") {
		t.Fatalf("the log holds a key: %q", out)
	}
}
