package web

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/lease"
)

// #2383: what a refusal passes over fails closed. A launcher that gives no
// key (no runs_as, a worker, no maker while sign-in is on), a run that
// never asked start_info (a hand-written prompt), a run that got a key, or
// a record that can't be read still holds the launcher.
func TestReviewersCantApproveNoKeyFailsClosed(t *testing.T) {
	t.Parallel()

	routine := launcher.Launcher{ID: "l-1", Repo: "acme/app", Host: "github.com", RepoID: "4242", Kind: "claude_code_task",
		Role: launcher.RoleBuilder, Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer},
		RunsAs: "octo", RunsAsID: 1, CreatedBy: "octo", CreatedByID: 1}
	for _, c := range []struct {
		name   string
		change func(*launcher.Launcher)
		bound  bool
		given  bool
		err    error
		noKeys bool // the server can't make keys
		want   bool
	}{
		{"bound, no key", nil, true, false, nil, false, false},
		// A launcher that gives approval keys isn't held by one refused
		// run, whatever its record says (#3202): two in a row hold it
		// (TestReviewersCantApproveTwoRefusedHold).
		{"never asked start_info", nil, false, false, nil, false, false},
		{"got a key", nil, true, true, nil, false, false},
		{"record unreadable", nil, true, false, errors.New("database down"), false, false},
		{"no runs_as", func(l *launcher.Launcher) { l.RunsAs, l.RunsAsID = "", 0 }, true, false, nil, false, true},
		{"a worker launcher", func(l *launcher.Launcher) { l.Kind, l.Roles, l.Role = launcher.KindWorker, nil, launcher.RoleReviewer }, true, false, nil, false, true},
		{"no code host repository", func(l *launcher.Launcher) { l.RepoID = "" }, true, false, nil, false, true},
		{"server makes no keys", nil, true, false, nil, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, app, db := reviewerKeySite(t, "octo", 1)
			ctx := context.Background()
			l := routine
			if c.change != nil {
				c.change(&l)
			}
			db.saved["l-1"] = l
			if c.noKeys {
				app.CILogins = nil
				app.ciOnce.Do(func() {}) // nothing to fall back on
			}
			ks := withKeyStates(db)
			st := launcher.Start{ID: "s-00000000a0", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 42,
				At: time.Now().Add(-time.Hour), CalledIn: time.Now().Add(-time.Hour), Result: launcher.ResultSent, MCPLogin: "octo", MCPID: 1}
			ks.addStart(st)
			if c.bound {
				if ok, err := db.BindStart(ctx, "acme/app", st.ID, lease.AccountHolder(1), ""); !ok || err != nil {
					t.Fatalf("bind: %v %v", ok, err)
				}
			}
			if c.given {
				ks.given[callInKey("acme/app", st.ID)] = true
			}
			ks.err = c.err
			app.Launch.Store = ks
			app.Events.Add(events.Event{At: time.Now().Add(-50 * time.Minute), Repo: "acme/app", Kind: events.ApproveRefused, PR: 42, Agent: "octo/rev-" + st.ID, MakerID: 1})
			got := app.heldNoRetry(ctx, "acme/app", []launcher.Launcher{l}, []launcher.Start{st})
			if (got["l-1"] != "") != c.want {
				t.Fatalf("named %v, want held %v", got, c.want)
			}
		})
	}
}

// #3202: a launcher whose reviewer starts get approval keys is held only
// when two of its runs in a row were refused, not by one.
func TestReviewersCantApproveTwoRefusedHold(t *testing.T) {
	t.Parallel()

	l := launcher.Launcher{ID: "l-1", Repo: "acme/app", Host: "github.com", RepoID: "4242", Kind: "claude_code_task",
		Role: launcher.RoleBuilder, Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer},
		RunsAs: "octo", RunsAsID: 1, CreatedBy: "octo", CreatedByID: 1}
	_, app, db := reviewerKeySite(t, "octo", 1)
	ctx := context.Background()
	db.saved["l-1"] = l
	ks := withKeyStates(db)
	app.Launch.Store = ks
	var starts []launcher.Start
	for i, id := range []string{"s-00000000b0", "s-00000000b1"} {
		at := time.Now().Add(time.Duration(i-2) * 20 * time.Minute)
		st := launcher.Start{ID: id, Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 42 + i,
			At: at, CalledIn: at, Result: launcher.ResultSent, MCPLogin: "octo", MCPID: 1}
		ks.addStart(st)
		if ok, err := db.BindStart(ctx, "acme/app", id, lease.AccountHolder(1), ""); !ok || err != nil {
			t.Fatalf("bind: %v %v", ok, err)
		}
		ks.given[callInKey("acme/app", id)] = true // got a key, approved without it
		app.Events.Add(events.Event{At: at.Add(5 * time.Minute), Repo: "acme/app", Kind: events.ApproveRefused, PR: 42 + i, Agent: "octo/rev-" + id, MakerID: 1})
		starts = append(starts, st)
		got := app.ReviewersCantApprove(ctx, "acme/app", []launcher.Launcher{l}, starts)
		if want := i == 1; (got["l-1"] != "") != want {
			t.Fatalf("after %d refused runs: named %v, want held %v", i+1, got, want)
		}
	}
}

// #3202: a launcher held after two refused runs in a row is held as
// no_key when neither run had a key to approve with: it got none, or it
// asked start_info again after its key was given ("already given"). A run
// that got a key and didn't ask again keeps it same_account. Which runs
// are passed over doesn't change: a run without a key after one that
// asked again is still passed over.
func TestReviewersCantApproveAskedAgainHoldsNoKey(t *testing.T) {
	t.Parallel()

	l := launcher.Launcher{ID: "l-1", Repo: "acme/app", Host: "github.com", RepoID: "4242", Kind: "claude_code_task",
		Role: launcher.RoleBuilder, Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer},
		RunsAs: "octo", RunsAsID: 1, CreatedBy: "octo", CreatedByID: 1}
	const (
		key   = iota // got a key
		none         // got none
		again        // got a key, then asked again and got none
	)
	for _, c := range []struct {
		name       string
		older, new int
		want       dispatch.CantApprove // "" when not held
	}{
		{"both had keys", key, key, dispatch.CantApproveSameAccount},
		{"both asked again", again, again, dispatch.CantApproveNoKey},
		{"none then asked again", none, again, dispatch.CantApproveNoKey},
		{"asked again then none", again, none, ""},
		{"key then asked again", key, again, dispatch.CantApproveSameAccount},
		{"asked again then key", again, key, dispatch.CantApproveSameAccount},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, app, db := reviewerKeySite(t, "octo", 1)
			ctx := context.Background()
			db.saved["l-1"] = l
			ks := withKeyStates(db)
			app.Launch.Store = ks
			now := time.Now()
			var starts []launcher.Start
			for i, id := range []string{"s-00000000c0", "s-00000000c1"} {
				at := now.Add(time.Duration(i-2) * 20 * time.Minute)
				st := launcher.Start{ID: id, Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 42,
					At: at, CalledIn: at, Result: launcher.ResultSent, MCPLogin: "octo", MCPID: 1}
				ks.addStart(st)
				starts = append(starts, st)
				if ok, err := db.BindStart(ctx, "acme/app", id, lease.AccountHolder(1), ""); !ok || err != nil {
					t.Fatalf("bind: %v %v", ok, err)
				}
				how := c.older
				if i == 1 {
					how = c.new
				}
				k := callInKey("acme/app", id)
				ks.given[k] = how != none
				ks.again[k] = how == again
				app.Events.Add(events.Event{At: at.Add(5 * time.Minute), Repo: "acme/app", Kind: events.ApproveRefused, PR: 42, Agent: "octo/rev-" + id, MakerID: 1})
			}
			if got := app.ReviewersCantApprove(ctx, "acme/app", []launcher.Launcher{l}, starts[1:]); len(got) != 0 {
				t.Fatalf("one refused run: named %v, want none", got)
			}
			if got := app.ReviewersCantApprove(ctx, "acme/app", []launcher.Launcher{l}, starts); got["l-1"] != c.want {
				t.Fatalf("named %v, want %q", got, c.want)
			}
		})
	}
}

// #2429: one reviewer run that took its start through start_info but got
// no approval key is passed over; two in a row hold the launcher again,
// unless the earlier one was cleared, got a key, or was made before the
// launcher was resumed.
func TestReviewersCantApproveRepeatedNoKey(t *testing.T) {
	t.Parallel()

	routine := launcher.Launcher{ID: "l-1", Repo: "acme/app", Host: "github.com", RepoID: "4242", Kind: "claude_code_task",
		Role: launcher.RoleBuilder, Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer},
		RunsAs: "octo", RunsAsID: 1, CreatedBy: "octo", CreatedByID: 1}
	for _, c := range []struct {
		name         string
		earlierKey   bool // the earlier run got a key
		earlierClear bool // the earlier run was handed a head to review
		resumed      bool // the launcher was resumed between the two
		unreadable   bool
		want         bool
		why          dispatch.CantApprove // its reason when held
	}{
		{name: "two in a row", want: true, why: dispatch.CantApproveNoKey},
		{name: "earlier got a key", earlierKey: true},
		{name: "earlier cleared", earlierClear: true},
		{name: "resumed between", resumed: true},
		{name: "record unreadable", unreadable: true, want: true, why: dispatch.CantApproveSameAccount},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, app, db := reviewerKeySite(t, "octo", 1)
			ctx := context.Background()
			db.saved["l-1"] = routine
			ks := withKeyStates(db)
			now := time.Now()
			var starts []launcher.Start
			for i, id := range []string{"s-00000000b0", "s-00000000b1"} {
				at := now.Add(time.Duration(i-2) * time.Hour)
				st := launcher.Start{ID: id, Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 42,
					At: at, CalledIn: at, Result: launcher.ResultSent, MCPLogin: "octo", MCPID: 1}
				ks.addStart(st)
				starts = append(starts, st)
				if ok, err := db.BindStart(ctx, "acme/app", id, lease.AccountHolder(1), ""); !ok || err != nil {
					t.Fatalf("bind: %v %v", ok, err)
				}
				app.Events.Add(events.Event{At: at.Add(10 * time.Minute), Repo: "acme/app", Kind: events.ApproveRefused, PR: 42, Agent: "octo/rev-" + id, MakerID: 1})
			}
			if c.earlierKey {
				ks.given[callInKey("acme/app", starts[0].ID)] = true
			}
			if c.earlierClear {
				app.Events.Add(events.Event{At: now.Add(-time.Hour - 30*time.Minute), Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 42,
					Agent: "octo/rev-" + starts[0].ID, Detail: "abc123 " + starts[0].ID, Holder: lease.AccountHolder(1)})
			}
			if c.resumed {
				app.Events.Add(events.Event{At: now.Add(-90 * time.Minute), Repo: "acme/app", Kind: events.LauncherResumed, Launcher: "l-1", Detail: describe(routine)})
			}
			if c.unreadable {
				ks.err = errors.New("database down")
			}
			app.Launch.Store = ks
			if got := app.heldNoRetry(ctx, "acme/app", []launcher.Launcher{routine}, starts[1:]); len(got) != 0 && !c.unreadable {
				t.Fatalf("one run without a key: named %v, want none", got)
			}
			if got := app.heldNoRetry(ctx, "acme/app", []launcher.Launcher{routine}, starts); (got["l-1"] != "") != c.want || c.want && got["l-1"] != c.why {
				t.Fatalf("named %v, want held %v for %q", got, c.want, c.why)
			}
		})
	}
}

// #2972: a launcher held for no approval key makes one new start after
// the server is deployed on a new commit; if that run gets no key again, it
// is held again. A launcher held for the same account stays held, a restart
// on the same commit makes no extra start, and a build without a version
// never counts as a deploy.
func TestReviewersCantApproveNoKeyTriesAgainAfterADeploy(t *testing.T) {
	t.Parallel()

	l := launcher.Launcher{ID: "l-1", Repo: "acme/app", Host: "github.com", RepoID: "4242", Kind: "claude_code_task",
		Role: launcher.RoleBuilder, Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer},
		RunsAs: "octo", RunsAsID: 1, CreatedBy: "octo", CreatedByID: 1}
	deploys := func(app *Server) (n int) {
		for _, e := range app.Events.KeptLonger("acme/app") {
			if e.Kind == events.ServerVersionChanged {
				n++
			}
		}
		return n
	}
	for _, c := range []struct {
		name       string
		commit     string
		again      bool // the runs asked start_info again (no key), else they had a key
		want       dispatch.CantApprove
		wantDeploy int
	}{
		{name: "no key", commit: "v1", again: true, want: "", wantDeploy: 1},
		{name: "same account", commit: "v1", again: false, want: dispatch.CantApproveSameAccount, wantDeploy: 1},
		{name: "no version", commit: "unknown", again: true, want: dispatch.CantApproveNoKey, wantDeploy: 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, app, db := reviewerKeySite(t, "octo", 1)
			ctx := context.Background()
			db.saved["l-1"] = l
			ks := withKeyStates(db)
			app.Launch.Store = ks
			now := time.Now()
			app.Now = func() time.Time { return now }
			app.Commit = c.commit
			var starts []launcher.Start
			refused := func(id string, at time.Time) {
				st := launcher.Start{ID: id, Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 42,
					At: at, CalledIn: at, Result: launcher.ResultSent, MCPLogin: "octo", MCPID: 1}
				ks.addStart(st)
				if ok, err := db.BindStart(ctx, "acme/app", id, lease.AccountHolder(1), ""); !ok || err != nil {
					t.Fatalf("bind: %v %v", ok, err)
				}
				k := callInKey("acme/app", id)
				ks.given[k] = !c.again
				ks.again[k] = c.again
				app.Events.Add(events.Event{At: at.Add(5 * time.Minute), Repo: "acme/app", Kind: events.ApproveRefused, PR: 42, Agent: "octo/rev-" + id, MakerID: 1})
				starts = append(starts, st)
			}
			held := func() dispatch.CantApprove {
				return app.ReviewersCantApprove(ctx, "acme/app", []launcher.Launcher{l}, starts)["l-1"]
			}

			// Two runs before the deploy hold it (the hold's reason is the test's).
			refused("s-00000000d0", now.Add(-60*time.Minute))
			refused("s-00000000d1", now.Add(-40*time.Minute))
			now = now.Add(-30 * time.Minute) // the first look after the deploy comes after both runs
			if c.commit != "unknown" && c.want == "" {
				if got := held(); got != "" {
					t.Fatalf("after the deploy: held %q, want one more start", got)
				}
			} else if got := held(); got != c.want {
				t.Fatalf("after the deploy: held %q, want %q", got, c.want)
			}
			if n := deploys(app); n != c.wantDeploy {
				t.Fatalf("deploy events: %d, want %d", n, c.wantDeploy)
			}

			// The same commit again (a restart, or another look): nothing new.
			held()
			if n := deploys(app); n != c.wantDeploy {
				t.Fatalf("deploy events after another look: %d, want %d", n, c.wantDeploy)
			}

			// The new start gets no key again: held again, and a later look keeps it.
			now = now.Add(20 * time.Minute)
			refused("s-00000000d2", now)
			now = now.Add(10 * time.Minute)
			want := c.want
			if want == "" {
				want = dispatch.CantApproveNoKey
			}
			if got := held(); got != want {
				t.Fatalf("after the new run was refused: held %q, want %q", got, want)
			}

			// A newer commit is one more try.
			if c.wantDeploy > 0 {
				app.Commit = "v2"
				now = now.Add(time.Minute)
				if want == dispatch.CantApproveNoKey {
					if got := held(); got != "" {
						t.Fatalf("after the next deploy: held %q, want one more start", got)
					}
				} else if got := held(); got != want {
					t.Fatalf("after the next deploy: held %q, want %q", got, want)
				}
			}
		})
	}
}

// #2972: a hold that first forms after the deploy is judged against the
// deploy (recorded at the first look), so runs made after it that got no
// key hold the launcher and are not given one more start.
func TestReviewersCantApproveNoKeyFormedAfterTheDeployStaysHeld(t *testing.T) {
	t.Parallel()

	_, app, db := reviewerKeySite(t, "octo", 1)
	ctx := context.Background()
	l := launcher.Launcher{ID: "l-1", Repo: "acme/app", Host: "github.com", RepoID: "4242", Kind: "claude_code_task",
		Role: launcher.RoleBuilder, Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer},
		RunsAs: "octo", RunsAsID: 1, CreatedBy: "octo", CreatedByID: 1}
	db.saved["l-1"] = l
	ks := withKeyStates(db)
	app.Launch.Store = ks
	now := time.Now()
	app.Now = func() time.Time { return now }
	app.Commit = "v1"
	if got := app.ReviewersCantApprove(ctx, "acme/app", []launcher.Launcher{l}, nil)["l-1"]; got != "" {
		t.Fatalf("nothing refused yet: held %q", got)
	}
	var starts []launcher.Start
	for i, id := range []string{"s-00000000e0", "s-00000000e1"} {
		now = now.Add(10 * time.Minute)
		st := launcher.Start{ID: id, Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 42 + i,
			At: now, CalledIn: now, Result: launcher.ResultSent, MCPLogin: "octo", MCPID: 1}
		ks.addStart(st)
		if ok, err := db.BindStart(ctx, "acme/app", id, lease.AccountHolder(1), ""); !ok || err != nil {
			t.Fatalf("bind: %v %v", ok, err)
		}
		k := callInKey("acme/app", id)
		ks.again[k] = true
		app.Events.Add(events.Event{At: now.Add(time.Minute), Repo: "acme/app", Kind: events.ApproveRefused, PR: 42 + i, Agent: "octo/rev-" + id, MakerID: 1})
		starts = append(starts, st)
	}
	now = now.Add(10 * time.Minute)
	if got := app.ReviewersCantApprove(ctx, "acme/app", []launcher.Launcher{l}, starts)["l-1"]; got != dispatch.CantApproveNoKey {
		t.Fatalf("held %q, want no key", got)
	}
}

// #3144: a reviewer run whose approval key couldn't be checked because
// GitHub didn't answer (a fake GitHub that fails the maker's write-access
// lookup once, then answers) and that is then refused through the
// connector doesn't hold its launcher, even as the second refused run in a
// row. The checks stay as strict: the connector's approval is still
// refused, the key works once GitHub answers, and a key whose maker lost
// write access is still refused, and its run's refusal holds the launcher.
func TestReviewersCantApproveGitHubUnanswered(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name string
		perm string // octo's answer to the write-access lookup
		held bool
	}{
		{"GitHub didn't answer", "outage", false},
		{"the maker lost write access", "read", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, app, h := mergeSite(t)
			db := withReviewerKey(t, app, "octo", 1)
			ks := withKeyStates(db)
			app.Launch.Store = ks
			ctx := context.Background()
			octo := connectorCtx("octo", 1)
			l := db.saved["l-1"]
			now := time.Now()
			var starts []launcher.Start
			for i, id := range []string{"s-00000000d0", "s-00000000d1"} {
				at := now.Add(time.Duration(i-2) * 10 * time.Minute)
				st := launcher.Start{ID: id, Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 42,
					At: at, CalledIn: at, Result: launcher.ResultSent, MCPLogin: "octo", MCPID: 1}
				ks.addStart(st)
				starts = append(starts, st)
			}
			// The first run got a key and approved without it: refused.
			if ok, err := db.BindStart(ctx, "acme/app", starts[0].ID, lease.AccountHolder(1), ""); !ok || err != nil {
				t.Fatalf("bind: %v %v", ok, err)
			}
			ks.given[callInKey("acme/app", starts[0].ID)] = true
			agent0, agent1 := "octo/rev-"+starts[0].ID, "octo/rev-"+starts[1].ID
			if _, err := app.approveAs(octo, agent0); err != errAccountClaimed {
				t.Fatalf("first run's connector approval: %v, want the account rule", err)
			}
			// The second run's key can't be used: GitHub fails the lookup
			// (or says the maker lost write access).
			key := startInfoAs(t, app, starts[1].ID).ApprovalKey
			if key == "" {
				t.Fatal("no approval key")
			}
			h.mu.Lock()
			h.octo = c.perm
			h.mu.Unlock()
			if _, _, err := app.mcpApprovalKey(octo, "acme/app", agent1, key); err == nil {
				t.Fatal("the key worked while its maker couldn't be checked or lost access")
			}
			h.mu.Lock()
			if c.perm == "outage" {
				h.octo = "" // GitHub answers again
			}
			h.mu.Unlock()
			// The run then approves through the connector: still refused.
			if _, err := app.approveAs(octo, agent1); err != errAccountClaimed {
				t.Fatalf("second run's connector approval: %v, want the account rule", err)
			}
			got := app.ReviewersCantApprove(ctx, "acme/app", []launcher.Launcher{l}, starts)
			if (got["l-1"] != "") != c.held {
				t.Fatalf("named %v, want held %v", got, c.held)
			}
			if c.held {
				return
			}
			if got := app.heldNoRetry(ctx, "acme/app", []launcher.Launcher{l}, starts); len(got) != 0 {
				t.Fatalf("the Setup page's read: named %v, want none", got)
			}
			// Once GitHub answers, the key works again.
			if _, _, err := app.mcpApprovalKey(octo, "acme/app", agent1, key); err != nil {
				t.Fatalf("the key once GitHub answers: %v", err)
			}
			// A refusal of the same run and pull request now that GitHub
			// answers is recorded, and holds as any refusal does.
			app.approveLimits().unanswered = &repoNotes{every: keyUnansweredFor, perRepo: refusedNotesPerRepo, repos: maxHistoryWarnings}
			if _, err := app.approveAs(octo, agent1); err != errAccountClaimed {
				t.Fatalf("connector approval once GitHub answers: %v, want the account rule", err)
			}
			if got := app.ReviewersCantApprove(ctx, "acme/app", []launcher.Launcher{l}, starts); got["l-1"] != dispatch.CantApproveSameAccount {
				t.Fatalf("after a refusal while GitHub answers: named %v, want same_account", got)
			}
		})
	}
}

// #3144: recordApproveRefused marks a refusal while GitHub's API limit holds
// back reads for the repository, so it holds no launcher; one recorded
// while GitHub answers isn't marked.
func TestRecordApproveRefusedMarksGitHubUnanswered(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	app.recordApproveRefused("acme/app", 42, "octo/rev-s-00000000e0", "s-00000000e0", 1, true)
	app.noteKeyUnanswered("acme/app", "S-00000000E1") // start IDs compare without case
	app.recordApproveRefused("acme/app", 42, "octo/rev-s-00000000e1", "s-00000000e1", 1, true)
	marked := map[string]string{}
	for _, e := range app.Events.KeptLonger("acme/app") {
		if e.Kind == events.ApproveRefused {
			marked[e.Agent] = e.Holder
			if e.Detail != refusedReviewed {
				t.Errorf("%s: Detail %q, want %q", e.Agent, e.Detail, refusedReviewed)
			}
		}
	}
	if h, ok := marked["octo/rev-s-00000000e0"]; !ok || h != "" {
		t.Errorf("while GitHub answers: recorded %v, holder %q, want unmarked", ok, h)
	}
	if h := marked["octo/rev-s-00000000e1"]; h != refusedGitHubUnanswered {
		t.Errorf("after the key couldn't be checked: holder %q, want %q", h, refusedGitHubUnanswered)
	}
}

// #3144: a held reviewer launcher makes one more reviewer start
// holdRetryAfter after its newest one (fake clock), for a same-account
// hold and a no-key hold alike. That start holds it again while its run
// is going, and once that run is refused too; a run that is handed a
// review clears it. The Setup page's read keeps the hold all along.
func TestReviewersCantApproveRetriesAfterHalfAnHour(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name  string
		given bool // the runs got an approval key
		want  dispatch.CantApprove
	}{
		{"same account", true, dispatch.CantApproveSameAccount},
		{"no key", false, dispatch.CantApproveNoKey},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, app, db := reviewerKeySite(t, "octo", 1)
			ctx := context.Background()
			l := db.saved["l-1"]
			ks := withKeyStates(db)
			app.Launch.Store = ks
			base := time.Date(2026, 11, 20, 18, 0, 0, 0, time.UTC)
			clock := base
			app.Now = func() time.Time { return clock }
			var starts []launcher.Start
			start := func(id string, at time.Time) {
				t.Helper()
				st := launcher.Start{ID: id, Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 42,
					At: at, CalledIn: at, Result: launcher.ResultSent, MCPLogin: "octo", MCPID: 1}
				ks.addStart(st)
				if ok, err := db.BindStart(ctx, "acme/app", id, lease.AccountHolder(1), ""); !ok || err != nil {
					t.Fatalf("bind: %v %v", ok, err)
				}
				ks.given[callInKey("acme/app", id)] = c.given
				starts = append(starts, st)
			}
			refuse := func(id string, at time.Time) {
				app.Events.Add(events.Event{At: at, Repo: "acme/app", Kind: events.ApproveRefused, PR: 42, Agent: "octo/rev-" + id, MakerID: 1})
			}
			held := func() dispatch.CantApprove {
				return app.ReviewersCantApprove(ctx, "acme/app", []launcher.Launcher{l}, starts)["l-1"]
			}
			start("s-00000000f0", base)
			refuse("s-00000000f0", base.Add(5*time.Minute))
			start("s-00000000f1", base.Add(10*time.Minute))
			refuse("s-00000000f1", base.Add(15*time.Minute))
			clock = base.Add(20 * time.Minute)
			if got := held(); got != c.want {
				t.Fatalf("after two refused runs: %q, want %q", got, c.want)
			}
			clock = base.Add(10*time.Minute + holdRetryAfter - time.Second)
			if got := held(); got != c.want {
				t.Fatalf("just before the retry: %q, want %q", got, c.want)
			}
			clock = base.Add(10*time.Minute + holdRetryAfter)
			if got := held(); got != "" {
				t.Fatalf("at the retry: %q, want none", got)
			}
			if got := app.heldNoRetry(ctx, "acme/app", []launcher.Launcher{l}, starts)["l-1"]; got != c.want {
				t.Fatalf("the Setup page's read at the retry: %q, want %q", got, c.want)
			}
			// The one more start: held again while its run is going.
			start("s-00000000f2", clock)
			if got := held(); got != c.want {
				t.Fatalf("while the retry's run is going: %q, want %q", got, c.want)
			}
			// Refused too: held again, until the next retry.
			refuse("s-00000000f2", clock.Add(5*time.Minute))
			retried := clock
			clock = retried.Add(10 * time.Minute)
			if got := held(); got != c.want {
				t.Fatalf("after the retry's run was refused: %q, want %q", got, c.want)
			}
			clock = retried.Add(holdRetryAfter)
			if got := held(); got != "" {
				t.Fatalf("at the next retry: %q, want none", got)
			}
			// That run is handed a review through its own key: cleared.
			start("s-00000000f3", clock)
			app.Events.Add(events.Event{At: clock.Add(time.Minute), Repo: "acme/app", Kind: events.Approved, PR: 42,
				Agent: "octo/rev-s-00000000f3", Holder: agenttoken.LauncherParentPrefix + "l-1"})
			clock = clock.Add(2 * time.Minute)
			if got := held(); got != "" {
				t.Fatalf("after the retry's run approved: %q, want none", got)
			}
			if got := app.heldNoRetry(ctx, "acme/app", []launcher.Launcher{l}, starts)["l-1"]; got != "" {
				t.Fatalf("the Setup page's read after the retry's run approved: %q, want none", got)
			}
		})
	}
}
