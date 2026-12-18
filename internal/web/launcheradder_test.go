package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/launcher"
)

// adderHost is a fake GitHub with the App installed on acme/app that
// answers each login's permission there as set (perm and the account ID
// the answer names; perm "outage" fails), counting the reads per login.
type adderHost struct {
	mu    sync.Mutex
	perms map[string]adderAnswer
	reads map[string]int
}

type adderAnswer struct {
	perm string
	id   int64
}

func (h *adderHost) set(login, perm string, id int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.perms[login] = adderAnswer{perm, id}
}

func (h *adderHost) readsOf(login string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reads[login]
}

// adderCopy is one server copy on host's fake GitHub, with its access
// answers saved in facts (a *memFacts, or an *adderStore over one) and its
// clock clock, logging into logs.
func adderCopy(t *testing.T, host *adderHost, facts LauncherStore, clock *factsClock, logs *bytes.Buffer) *Server {
	t.Helper()
	routes := githubtest.Routes{
		"/repos/acme/app/installation":       `{"id":7}`,
		"/app/installations/7/access_tokens": `{"token":"ghs_x","expires_at":"2099-01-01T00:00:00Z"}`,
	}
	// The permission reads are counted and answered from host; the rest
	// is routes.
	const collaborators = "/repos/acme/app/collaborators"
	gh := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userPath := path.Dir(r.URL.Path) // …/collaborators/<login>
		if path.Base(r.URL.Path) != "permission" || path.Dir(userPath) != collaborators {
			routes.ServeHTTP(w, r)
			return
		}
		login := path.Base(userPath)
		host.mu.Lock()
		host.reads[login]++
		a, ok := host.perms[login]
		host.mu.Unlock()
		switch {
		case !ok:
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		case a.perm == "outage":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, `{"message":"Server Error"}`)
		default:
			json.NewEncoder(w).Encode(map[string]any{"permission": a.perm, "user": map[string]any{"id": a.id}})
		}
	}))
	t.Cleanup(gh.Close)
	app := ghapp.New(7, mcpAppKey(t), gh.URL)
	app.HTTP = githubtest.HTTP(gh)
	s := &Server{
		GitHub: &github.Client{BaseURL: gh.URL, HTTP: githubtest.HTTP(gh), RepoToken: app.RepoToken},
		App:    app,
		Log:    slog.New(slog.NewTextHandler(logs, nil)),
		Now:    clock.now,
	}
	s.Launch.Store = facts
	return s
}

func newAdderHost() *adderHost {
	return &adderHost{perms: map[string]adderAnswer{}, reads: map[string]int{}}
}

// byAdder is a launcher on acme/app added by login (account id).
func byAdder(id, login string, accountID int64) launcher.Launcher {
	return launcher.Launcher{ID: id, Repo: "acme/app", Kind: "webhook", Role: launcher.RoleBuilder, URL: "https://hooks.example.com/start",
		Sealed: []byte("sealed-s3cret-bytes"), CreatedBy: login, CreatedByID: accountID}
}

// A launcher whose adder lost write access is named with the hold's words;
// one whose adder writes isn't; several launchers by one adder make one
// read; a login now held by another account counts as gone; launchers with
// no person as adder aren't named and cost no read (#5313).
func TestAddersGone(t *testing.T) {
	t.Parallel()
	host, facts, clock, logs := newAdderHost(), newMemFacts(), newFactsClock(), &bytes.Buffer{}
	host.set("octo", "read", 1)
	host.set("bob", "write", 2)
	host.set("carol", "admin", 3) // carol's login now belongs to account 3
	s := adderCopy(t, host, facts, clock, logs)
	// acme's access webhooks arrive, so saved answers last past permTTL.
	noteGroup(context.Background(), s, eventsAccess, "acme")
	ls := []launcher.Launcher{
		byAdder("l-octo-a", "octo", 1), byAdder("l-octo-b", "octo", 1), byAdder("l-octo-c", "Octo", 1),
		byAdder("l-bob", "bob", 2),
		byAdder("l-carol", "carol", 9),
		byAdder("l-nobody", "", 0), byAdder("l-key", launcherBy, 0), byAdder("l-worker", "Mergepace (a worker waited)", 0),
		byAdder("l-pages", pagePauseBy(""), 0),
	}
	got := s.AddersGone(context.Background(), "acme/app", ls)
	want := map[string]string{
		"l-octo-a": "stopped: octo, who added it, no longer has write access to acme/app",
		"l-octo-b": "stopped: octo, who added it, no longer has write access to acme/app",
		"l-octo-c": "stopped: Octo, who added it, no longer has write access to acme/app",
		"l-carol":  "stopped: carol, who added it, no longer has write access to acme/app",
	}
	if len(got) != len(want) {
		t.Fatalf("named %v, want %v", got, want)
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: %q, want %q", id, got[id], w)
		}
	}
	if n := host.readsOf("octo") + host.readsOf("Octo"); n != 1 {
		t.Errorf("octo's three launchers made %d reads, want 1", n)
	}
	for _, l := range ls {
		if !bytes.Equal(l.Sealed, []byte("sealed-s3cret-bytes")) {
			t.Errorf("%s: the sealed secret was changed", l.ID)
		}
	}
	if strings.Contains(logs.String(), "s3cret") {
		t.Fatalf("a secret was logged:\n%s", logs)
	}

	// With no events, a later run (and another copy after a restart) uses
	// the saved answers: no new read.
	clock.add(10 * time.Minute)
	before := host.readsOf("octo") + host.readsOf("bob")
	b := adderCopy(t, host, facts, clock, logs)
	if got := b.AddersGone(context.Background(), "acme/app", ls); len(got) != len(want) {
		t.Fatalf("after a restart: named %v", got)
	}
	if after := host.readsOf("octo") + host.readsOf("bob"); after != before {
		t.Fatalf("a run with no events asked GitHub again (%d reads, then %d)", before, after)
	}
}

// adderStore is memFacts that also keeps the adders' account IDs
// (AdderIDSetter: never over one already kept, as store.DB) and answers
// whether a launcher's starts keep another account (other).
type adderStore struct {
	*memFacts
	mu     sync.Mutex
	adders map[string]int64 // launcher ID → its adder's kept account ID
	runsAs map[string]int64 // launcher ID → its runs_as account ID kept with it
	other  map[string]bool  // launcher ID → its starts keep another account
}

func newAdderStore() *adderStore {
	return &adderStore{memFacts: newMemFacts(), adders: map[string]int64{}, runsAs: map[string]int64{}, other: map[string]bool{}}
}

func (a *adderStore) SetLauncherAdderID(_ context.Context, id, login string, accountID int64, runsAsToo bool) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.adders[id] != 0 || accountID <= 0 || login == "" {
		return false, nil
	}
	a.adders[id] = accountID
	if runsAsToo {
		a.runsAs[id] = accountID
	}
	return true, nil
}

func (a *adderStore) StartsKeepOtherAccount(_ context.Context, _, id string, _ int64) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.other[id], nil
}

func (a *adderStore) kept(id string) (adder, runsAs int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.adders[id], a.runsAs[id]
}

// reload is ls as a run reads it again from the store: with the IDs kept
// for the launchers that had none.
func (a *adderStore) reload(ls []launcher.Launcher) []launcher.Launcher {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := slices.Clone(ls)
	for i, l := range out {
		if l.CreatedByID == 0 {
			out[i].CreatedByID = a.adders[l.ID]
		}
		if l.RunsAsID == 0 {
			out[i].RunsAsID = a.runsAs[l.ID]
		}
	}
	return out
}

// memberRemoved delivers acme/app's member webhook for login to s, which
// drops the saved access answers.
func memberRemoved(t *testing.T, s *Server, login string) {
	t.Helper()
	var p webhookPayload
	if err := json.Unmarshal([]byte(`{"action":"removed","repository":{"full_name":"acme/app"},"member":{"login":"`+login+`"}}`), &p); err != nil {
		t.Fatal(err)
	}
	s.accessEvent(context.Background(), "member", &p)
}

// A launcher saved before adders' IDs were kept (ID 0) is checked by its
// login once; the account that answer names is kept on each such launcher
// (#5342), so a later run (after a restart too) checks by that ID and asks
// nothing, and a member webhook makes the next run read it again and stop
// the launcher with no wait for a timer.
func TestAddersGoneOldLauncherAndWebhook(t *testing.T) {
	t.Parallel()
	host, st, clock, logs := newAdderHost(), newAdderStore(), newFactsClock(), &bytes.Buffer{}
	host.set("old", "write", 5)
	ls := []launcher.Launcher{byAdder("l-old-a", "old", 0), byAdder("l-old-b", "old", 0)}
	s := adderCopy(t, host, st, clock, logs)
	ctx := context.Background()
	noteGroup(ctx, s, eventsAccess, "acme")
	if got := s.AddersGone(ctx, "acme/app", ls); len(got) != 0 || host.readsOf("old") != 1 {
		t.Fatalf("named %v after %d reads: want none, one read", got, host.readsOf("old"))
	}
	for _, l := range ls {
		if id, _ := st.kept(l.ID); id != 5 {
			t.Fatalf("%s: adder ID %d kept, want 5", l.ID, id)
		}
	}
	ls = st.reload(ls)
	host.set("old", "none", 5) // removed on GitHub; the webhook hasn't come yet
	clock.add(10 * time.Minute)
	b := adderCopy(t, host, st, clock, logs)
	if got := b.AddersGone(ctx, "acme/app", ls); len(got) != 0 || host.readsOf("old") != 1 {
		t.Fatalf("before the webhook: named %v after %d reads: want the saved answer", got, host.readsOf("old"))
	}

	memberRemoved(t, b, "old")
	got := b.AddersGone(ctx, "acme/app", ls)
	if got["l-old-a"] == "" || got["l-old-b"] == "" || host.readsOf("old") != 2 {
		t.Fatalf("after the member webhook: named %v after %d reads: want both, one more read", got, host.readsOf("old"))
	}
}

// Once an old launcher's adder ID is kept, the login passing to another
// person with write access doesn't keep the launcher working, after the
// webhook drops the saved answers: on another copy that reads the kept ID
// from the store, and on the same copy whose store couldn't keep it
// (#5342).
func TestAddersGoneOldLauncherLoginChangesHands(t *testing.T) {
	t.Parallel()
	const why = "stopped: octo, who added it, no longer has write access to acme/app"
	ctx := context.Background()
	for _, saved := range []bool{true, false} {
		host, st, clock, logs := newAdderHost(), newAdderStore(), newFactsClock(), &bytes.Buffer{}
		host.set("octo", "write", 1)
		ls := []launcher.Launcher{byAdder("l-old", "octo", 0)}
		var store LauncherStore = st
		if !saved {
			store = st.memFacts // can't keep IDs: this copy's memory only
		}
		s := adderCopy(t, host, store, clock, logs)
		noteGroup(ctx, s, eventsAccess, "acme")
		if got := s.AddersGone(ctx, "acme/app", ls); len(got) != 0 {
			t.Fatalf("saved %v: named %v, want none", saved, got)
		}
		// octo renames; another person with write access takes the login,
		// and the member webhook drops the saved answers.
		host.set("octo", "write", 2)
		memberRemoved(t, s, "octo")
		clock.add(10 * time.Minute)
		check := s
		if saved {
			ls = st.reload(ls)
			check = adderCopy(t, host, st, clock, logs)
		}
		if got := check.AddersGone(ctx, "acme/app", ls); got["l-old"] != why {
			t.Fatalf("saved %v: after the login changed hands: named %v, want %q", saved, got, why)
		}
		if id, _ := st.kept("l-old"); saved && id != 1 {
			t.Fatalf("kept adder ID %d, want 1 (never overwritten)", id)
		}
	}
}

// Nothing is kept for an adder that doesn't write now, whose login names
// no account (fail closed), or whose launcher already has an ID; an old
// launcher that runs as its adder's login gets that ID as its runs_as
// account too, unless the login already changed hands (its runs_as
// account, its starts' account or the account another launcher keeps for
// it is another one: it stops) (#5342).
func TestAddersGoneKeepsOnlyWhatItMay(t *testing.T) {
	t.Parallel()
	host, st, clock, logs := newAdderHost(), newAdderStore(), newFactsClock(), &bytes.Buffer{}
	host.set("octo", "write", 1)
	host.set("reader", "read", 3)
	host.set("noid", "write", 0) // an answer that names no account
	host.set("carol", "write", 3)
	host.set("dave", "write", 4) // dave's login now belongs to account 4
	host.set("erin", "write", 5) // erin's too: l-was runs as account 7
	s := adderCopy(t, host, st, clock, logs)
	runsAs := func(l launcher.Launcher, login string, id int64) launcher.Launcher {
		l.RunsAs, l.RunsAsID = login, id
		return l
	}
	ls := []launcher.Launcher{
		byAdder("l-ghost", "ghost", 0), byAdder("l-reader", "reader", 0), byAdder("l-noid", "noid", 0),
		byAdder("l-kept", "carol", 9),
		byAdder("l-dave-new", "dave", 0), byAdder("l-dave-old", "dave", 8),
		runsAs(byAdder("l-self", "octo", 0), "Octo", 0),
		runsAs(byAdder("l-bot", "octo", 0), "bot", 0),
		runsAs(byAdder("l-was", "erin", 0), "erin", 7),
		runsAs(byAdder("l-starts", "octo", 0), "octo", 0),
	}
	st.other["l-starts"] = true
	got := s.AddersGone(context.Background(), "acme/app", ls)
	for _, id := range []string{"l-ghost", "l-reader", "l-noid", "l-kept", "l-dave-new", "l-dave-old", "l-was", "l-starts"} {
		if got[id] == "" || !strings.HasPrefix(got[id], "stopped: ") {
			t.Errorf("%s: %q, want stopped", id, got[id])
		}
		if adder, _ := st.kept(id); adder != 0 {
			t.Errorf("%s: adder ID %d kept, want none", id, adder)
		}
	}
	if got["l-self"] != "" || got["l-bot"] != "" {
		t.Fatalf("named %v: want l-self and l-bot working", got)
	}
	if adder, ra := st.kept("l-self"); adder != 1 || ra != 1 {
		t.Errorf("l-self: kept %d/%d, want 1 as adder and runs_as", adder, ra)
	}
	if adder, ra := st.kept("l-bot"); adder != 1 || ra != 0 {
		t.Errorf("l-bot: kept %d/%d, want 1 as adder only", adder, ra)
	}
}

// When the adder's access can't be read, the launcher starts nothing this
// run, and the next run asks again (nothing kept from the failure).
func TestAddersGoneUnreadable(t *testing.T) {
	t.Parallel()
	host, facts, clock, logs := newAdderHost(), newMemFacts(), newFactsClock(), &bytes.Buffer{}
	host.set("octo", "outage", 1)
	s := adderCopy(t, host, facts, clock, logs)
	ls := []launcher.Launcher{byAdder("l-octo", "octo", 1), byAdder("l-old", "octo", 0)}
	ctx := context.Background()
	got := s.AddersGone(ctx, "acme/app", ls)
	// The hold reads "Builder is stopped: couldn't check whether …".
	for _, id := range []string{"l-octo", "l-old"} {
		if got[id] != "stopped: couldn't check whether octo, who added it, still has write access" {
			t.Fatalf("%s: %q", id, got[id])
		}
	}
	if strings.Contains(logs.String(), "s3cret") || strings.Contains(logs.String(), "ghs_x") {
		t.Fatalf("a secret was logged:\n%s", logs)
	}
	before := host.readsOf("octo")
	host.set("octo", "write", 1)
	if got := s.AddersGone(ctx, "acme/app", ls); len(got) != 0 || host.readsOf("octo") == before {
		t.Fatalf("next run: named %v, reads %d then %d: want it asked again and working", got, before, host.readsOf("octo"))
	}
}

// Without the App, the code host's own answer counts, matched by ID the
// same way.
func TestAddersGoneWithoutApp(t *testing.T) {
	t.Parallel()
	host, facts, clock, logs := newAdderHost(), newMemFacts(), newFactsClock(), &bytes.Buffer{}
	host.set("octo", "write", 1)
	host.set("carol", "write", 3)
	host.set("dan", "read", 4)
	s := adderCopy(t, host, facts, clock, logs)
	s.App = nil
	got := s.AddersGone(context.Background(), "acme/app", []launcher.Launcher{
		byAdder("l-octo", "octo", 1), byAdder("l-old", "octo", 0), byAdder("l-carol", "carol", 9), byAdder("l-dan", "dan", 4)})
	if len(got) != 2 || got["l-carol"] == "" || got["l-dan"] == "" {
		t.Fatalf("named %v: want carol's (another account) and dan's (read only)", got)
	}
}
