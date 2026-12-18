package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

// can-merge decides under the rules of the repository with the current
// ID: a replaced repository's answer uses the defaults and says so; while
// the ID can't be read nothing is decided (503).
func TestAPICanMergeChecksTheRepoID(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	h := &repoIDHost{}
	withRepoIDs(app, h)
	routeByRepoID(app)
	people, _ := mergerule.Preset("people_only")
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.Host, st.RepoID = &people, app.GitHub.Host(), "42"
	saveWithID(t, app, h, st)
	kind := func(out map[string]any) any { o, _ := out["outcome"].(map[string]any); return o["kind"] }

	code, out := canMerge(t, srv.URL, 42)
	if code != http.StatusServiceUnavailable || !strings.Contains(out["error"].(string), settings.ErrRepoIDUnknown.Error()) {
		t.Fatalf("ID unknown: %d %v", code, out)
	}
	h.set("acme/app", "42")
	app.forgetMerge("acme/app")
	if code, out = canMerge(t, srv.URL, 42); code != http.StatusOK || kind(out) != mergerule.People {
		t.Fatalf("own rules: %d %v", code, out)
	}
	h.set("acme/app", "43")
	app.forgetMerge("acme/app")
	code, out = canMerge(t, srv.URL, 42)
	if code != http.StatusOK || kind(out) != mergerule.ReviewerAgent || !strings.HasPrefix(out["why"].(string), settings.ErrReplaced.Error()) {
		t.Fatalf("replaced: %d %v; want the default rules, saying so", code, out)
	}
}

// A kept "not yet" decision is for the repository with the ID it was made
// for: once the name belongs to another repository, the next can-merge
// decides again under that one's rules, without waiting for the kept
// decision to expire or anything dropping it.
func TestDecideMergeKeptOnlyForItsRepoID(t *testing.T) {
	t.Parallel()

	srv, app, gh := mergeSite(t)
	h := &repoIDHost{}
	withRepoIDs(app, h)
	h.set("acme/app", "42")
	people, _ := mergerule.Preset("people_only")
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge, st.Host, st.RepoID = &people, app.GitHub.Host(), "42"
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	kind := func(out map[string]any) any { o, _ := out["outcome"].(map[string]any); return o["kind"] }
	if code, out := canMerge(t, srv.URL, 42); code != http.StatusOK || kind(out) != mergerule.People {
		t.Fatalf("own rules: %d %v", code, out)
	}
	reads := func() int { gh.mu.Lock(); defer gh.mu.Unlock(); return gh.reads }
	before := reads()
	// Same ID: the kept decision is reused (no new read).
	if code, out := canMerge(t, srv.URL, 42); code != http.StatusOK || kind(out) != mergerule.People || reads() != before {
		t.Fatalf("same ID: %d %v, reads %d -> %d; want the kept decision", code, out, before, reads())
	}
	// Replaced: decided again, under the defaults, saying so.
	h.set("acme/app", "43")
	code, out := canMerge(t, srv.URL, 42)
	if code != http.StatusOK || kind(out) != mergerule.ReviewerAgent || !strings.HasPrefix(out["why"].(string), settings.ErrReplaced.Error()) || reads() == before {
		t.Fatalf("replaced: %d %v; want a new decision under the default rules", code, out)
	}
}

// One merge decision reads the repository's ID once: the rules and who
// counts as an agent come from the same read of the settings, so they
// can't be of two different repositories.
func TestDecideMergeReadsTheRepoIDOnce(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	h := &repoIDHost{}
	withRepoIDs(app, h)
	h.set("acme/app", "42")
	if _, err := app.decideMerge(context.Background(), "acme/app", 42); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	n := h.n
	h.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d reads of the repository's ID; want 1", n)
	}
}

// Who counts as an agent in a merge decision follows the settings in force
// for the repository's current ID too: after a replacement, a pull request
// that only the old repository's saved agent lists name is not an agent's
// (so neither agents' rules nor Mergepace's own merging apply to it).
func TestMergeFactsAgentListsCheckTheRepoID(t *testing.T) {
	t.Parallel()

	_, app, gh := mergeSite(t)
	h := &repoIDHost{}
	withRepoIDs(app, h)
	gh.mu.Lock()
	gh.ref, gh.author = "mybots/x", "helper-account"
	gh.mu.Unlock()
	st := settings.From("acme/app", app.Settings.Base)
	st.AgentBranchPrefixes, st.AgentAuthors = []string{"mybots/"}, []string{"helper-account"}
	st.Host, st.RepoID = app.GitHub.Host(), "42"
	saveWithID(t, app, h, st)
	ctx := context.Background()

	if _, _, _, err := app.prFactsListed(ctx, "acme/app", 42); !errors.Is(err, settings.ErrRepoIDUnknown) {
		t.Fatalf("ID unknown: %v; want no decision", err)
	}
	h.set("acme/app", "42")
	f, _, who, err := app.prFactsListed(ctx, "acme/app", 42)
	if err != nil || !f.ByAgent || !who.listed {
		t.Fatalf("own lists: by agent %v, listed %v, %v; want an agent's", f.ByAgent, who.listed, err)
	}
	h.set("acme/app", "43")
	f, _, who, err = app.prFactsListed(ctx, "acme/app", 42)
	if err != nil || f.ByAgent || who.listed {
		t.Fatalf("replaced: by agent %v, listed %v, %v; want the old lists not used", f.ByAgent, who.listed, err)
	}
}

// #1720: POST /api/v1/can-merge only reads, so the maker check treats it
// as a read (#1677); every other POST changes something.
func TestCanMergeCountsAsARead(t *testing.T) {
	t.Parallel()

	for path, method := range apiMethods {
		r := httptest.NewRequest(method, path, nil)
		want := method != http.MethodGet && method != http.MethodHead && path != "/api/v1/can-merge"
		if got := apiWrites(r); got != want {
			t.Errorf("%s %s: writes %v, want %v", method, path, got, want)
		}
	}
	if apiWrites(httptest.NewRequest(http.MethodGet, "/api/v1/can-merge", nil)) {
		t.Error("GET counted as a write")
	}
}

// #2383: start_info records that a reviewer start's run got its approval
// key before it makes one; when that can't be recorded, the run gets none,
// so a run with a key never reads as one without.
func TestReviewerApprovalKeyRecorded(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		_, app, db := reviewerKeySite(t, "octo", 1)
		ks := withKeyStates(db)
		if fail {
			ks.err = errors.New("database down")
		}
		app.Launch.Store = ks
		// start_info reads the start before the record fails.
		st, ok, err := db.Start(context.Background(), "acme/app", "s-00000000a1")
		if err != nil || !ok {
			t.Fatalf("start: %v %v", ok, err)
		}
		ans, err := app.startInfo(connectorCtx("octo", 1), st, lease.AccountHolder(1), "octo")
		if err != nil {
			t.Fatal(err)
		}
		if got := ans.ApprovalKey != ""; got == fail {
			t.Fatalf("record fails %v: key given %v", fail, got)
		}
		if !fail && !ks.given[callInKey("acme/app", "s-00000000a1")] {
			t.Fatal("the key was given but not recorded")
		}
		// A builder start records nothing.
		ks.err = nil
		if ans := startInfoAs(t, app, "s-00000000b1"); ans.ApprovalKey != "" || ks.given[callInKey("acme/app", "s-00000000b1")] {
			t.Fatal("a builder start got or recorded a key")
		}
	}
}

// #3167: each way a reviewer start's run gets no approval key through the
// connector logs one Warn line with its reason (repo, start, launcher;
// never a key) and says it in approval_key_missing, with
// account_claimed_tasks when the account claimed tasks there (octo's
// builder did, in reviewerKeySite), so the run stops before reviewing. A
// budget held back by GitHub's API limit says so, not a silent "". No key
// is still no counted approval: the approval without one is refused.
func TestReviewerApprovalKeyMissingSaysWhy(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		setup func(app *Server, db *startsDB, st *launcher.Start, ctx *context.Context)
		want  string
	}{
		{"no account ID", func(_ *Server, _ *startsDB, _ *launcher.Start, ctx *context.Context) {
			*ctx = connectorCtx("octo", 0)
		}, keyMissingNoAccount},
		{"no key store", func(app *Server, _ *startsDB, _ *launcher.Start, _ *context.Context) {
			app.CILogins = nil
		}, keyMissingNoKeys},
		{"no signer", func(app *Server, _ *startsDB, _ *launcher.Start, _ *context.Context) {
			app.Tokens = nil
		}, keyMissingNoKeys},
		{"launcher unread", func(app *Server, db *startsDB, _ *launcher.Start, _ *context.Context) {
			app.Launch.Store = launchersDownDB{db}
		}, keyMissingLauncherUnread},
		{"launcher removed", func(_ *Server, _ *startsDB, st *launcher.Start, _ *context.Context) {
			st.LauncherID = "l-9"
		}, keyMissingLauncherGone},
		{"worker", func(_ *Server, db *startsDB, _ *launcher.Start, _ *context.Context) {
			l := db.saved["l-1"]
			l.Kind = launcher.KindWorker
			db.saved["l-1"] = l
		}, keyMissingOwnKeys},
		{"no reviewers", func(_ *Server, db *startsDB, _ *launcher.Start, _ *context.Context) {
			l := db.saved["l-1"]
			l.Roles = []launcher.Role{launcher.RoleBuilder}
			db.saved["l-1"] = l
		}, keyMissingNoReviewer},
		{"no runs_as", func(_ *Server, db *startsDB, _ *launcher.Start, _ *context.Context) {
			l := db.saved["l-1"]
			l.RunsAs, l.RunsAsID = "", 0
			db.saved["l-1"] = l
		}, keyMissingNoRunsAs},
		{"no repository ID", func(_ *Server, db *startsDB, _ *launcher.Start, _ *context.Context) {
			l := db.saved["l-1"]
			l.RepoID = ""
			db.saved["l-1"] = l
		}, keyMissingNoRepoID},
		{"GitHub's API limit", func(app *Server, db *startsDB, _ *launcher.Start, _ *context.Context) {
			l := db.saved["l-1"]
			l.RunsAsID = 0
			db.saved["l-1"] = l
			app.GitHub = usersHost(t, http.StatusInternalServerError, `{}`, 600)
		}, keyMissingGitHubLimit},
		{"account unread", func(app *Server, db *startsDB, _ *launcher.Start, _ *context.Context) {
			l := db.saved["l-1"]
			l.RunsAsID = 0
			db.saved["l-1"] = l
			app.GitHub = usersHost(t, http.StatusInternalServerError, `{}`, 4000)
		}, keyMissingAccountUnread},
		{"login changed hands", func(app *Server, db *startsDB, _ *launcher.Start, _ *context.Context) {
			l := db.saved["l-1"]
			l.RunsAsID = 0
			db.saved["l-1"] = l
			app.GitHub = usersHost(t, http.StatusOK, `{"id":7}`, 4000) // its builder start called in as 1
		}, keyMissingAccountDisputed},
		{"account not found", func(app *Server, db *startsDB, _ *launcher.Start, _ *context.Context) {
			l := db.saved["l-1"]
			l.RunsAsID = 0
			db.saved["l-1"] = l
			app.GitHub = usersHost(t, http.StatusNotFound, `{}`, 4000)
		}, keyMissingAccountGone},
		{"another account", func(_ *Server, db *startsDB, _ *launcher.Start, _ *context.Context) {
			l := db.saved["l-1"]
			l.RunsAsID = 9
			db.saved["l-1"] = l
		}, keyMissingOtherAccount},
		{"not recorded", func(app *Server, db *startsDB, _ *launcher.Start, _ *context.Context) {
			ks := withKeyStates(db)
			ks.err = errors.New("database down")
			app.Launch.Store = ks
		}, keyMissingNotRecorded},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, app, db := reviewerKeySite(t, "octo", 1)
			var logs lockedBuffer
			app.Log = slog.New(slog.NewTextHandler(&logs, nil))
			st, ok, err := db.Start(context.Background(), "acme/app", "s-00000000a1")
			if err != nil || !ok {
				t.Fatalf("start: %v %v", ok, err)
			}
			ctx := connectorCtx("octo", 1)
			c.setup(app, db, &st, &ctx)
			ans, err := app.startInfo(ctx, st, lease.AccountHolder(1), "octo")
			if err != nil {
				t.Fatal(err)
			}
			if ans.ApprovalKey != "" || ans.ApprovalKeyMissing != c.want {
				t.Fatalf("key given %v, approval_key_missing %q, want %q", ans.ApprovalKey != "", ans.ApprovalKeyMissing, c.want)
			}
			// octo's builder claimed a task here; a sign-in with no account
			// ID can't be told, and approve_pr refuses it anyway.
			if want := c.want != keyMissingNoAccount; ans.AccountClaimedTasks != want {
				t.Fatalf("account_claimed_tasks %v, want %v", ans.AccountClaimedTasks, want)
			}
			var warns []string
			for _, line := range strings.Split(logs.String(), "\n") {
				if strings.Contains(line, "gets no approval key") {
					warns = append(warns, line)
				}
			}
			if len(warns) != 1 {
				t.Fatalf("want one log line, got %q", warns)
			}
			for _, want := range []string{"level=WARN", "repo=acme/app", "start=s-00000000a1", "launcher=" + st.LauncherID, "reason=" + fmt.Sprintf("%q", c.want)} {
				if !strings.Contains(warns[0], want) {
					t.Errorf("log line %q doesn't have %q", warns[0], want)
				}
			}
			if strings.Contains(warns[0], agenttoken.Prefix) {
				t.Errorf("log line holds a key: %q", warns[0])
			}
			raw, _ := json.Marshal(ans)
			if !strings.Contains(string(raw), `"approval_key_missing":`) || strings.Contains(string(raw), `"approval_key":`) {
				t.Fatalf("answer: %s", raw)
			}
		})
	}
}

// #3167: the reasons start_info can't reach (the start's window passes
// with it), and a second ask after the key was given; a builder start, and
// a reviewer start that gets its key, log nothing and say no reason.
func TestReviewerApprovalKeyMissingOther(t *testing.T) {
	t.Parallel()
	_, app, db := reviewerKeySite(t, "octo", 1)
	var logs lockedBuffer
	app.Log = slog.New(slog.NewTextHandler(&logs, nil))
	octo := connectorCtx("octo", 1)
	if ans := startInfoAs(t, app, "s-00000000b1"); ans.ApprovalKeyMissing != "" || ans.AccountClaimedTasks {
		t.Fatalf("a builder start: %+v", ans)
	}
	if ans := startInfoAs(t, app, "s-00000000a1"); ans.ApprovalKey == "" || ans.ApprovalKeyMissing != "" || ans.AccountClaimedTasks {
		t.Fatalf("the key: given %v, missing %q", ans.ApprovalKey != "", ans.ApprovalKeyMissing)
	}
	if strings.Contains(logs.String(), "gets no approval key") {
		t.Fatalf("logged without a reason: %s", logs.String())
	}
	if ans := startInfoAs(t, app, "s-00000000a1"); ans.ApprovalKey != "" || ans.ApprovalKeyMissing != keyMissingGivenAlready {
		t.Fatalf("asked again: given %v, missing %q", ans.ApprovalKey != "", ans.ApprovalKeyMissing)
	}
	if n := strings.Count(logs.String(), `reason="its key was given already"`); n != 1 {
		t.Fatalf("asked again: %d log lines", n)
	}
	st, _, _ := db.Start(context.Background(), "acme/app", "s-00000000a1")
	st.ID, st.At = "s-00000000a9", time.Now().Add(-launcher.StartInfoWindow-time.Minute)
	if key, why, _ := app.reviewerApprovalKey(octo, st); key != "" || why != keyMissingStartEnded {
		t.Fatalf("an old start: given %v, why %q", key != "", why)
	}
}
