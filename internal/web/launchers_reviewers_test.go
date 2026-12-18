package web

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/lease"
)

// A launcher is named when its newest reviewer start that was refused or
// cleared was refused for the account rule (#1901). A run that approves
// with a reviewer key, or was handed a head itself, though it called in
// through the connector as the builders' account, isn't, and a newer run's
// approval clears an older run's refusal. The hand-out the dispatcher
// records when it makes the start clears nothing. A refusal of another
// account than the start's holds nothing. Any reviewer key for the
// repository lifts it, even one made before the refusal; a builder's key
// or another repository's doesn't.
func TestReviewersCantApprove(t *testing.T) {
	t.Parallel()
	app, _, _ := launcherServer(t)
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	team := launcher.Launcher{ID: "l-team", Repo: "acme/app", Role: launcher.RoleBuilder, Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer}}
	rev := launcher.Launcher{ID: "l-rev", Repo: "acme/app", Role: launcher.RoleReviewer}
	keyed := launcher.Launcher{ID: "l-key", Repo: "acme/app", Role: launcher.RoleReviewer}
	builder := launcher.Launcher{ID: "l-build", Repo: "acme/app", Role: launcher.RoleBuilder}
	start := func(id, launcherID string, role launcher.Role, ago time.Duration) launcher.Start {
		// Every run calls in through the connector as the builders' account.
		return launcher.Start{ID: id, Repo: "acme/app", LauncherID: launcherID, Role: role, At: now.Add(-ago - time.Minute), CalledIn: now.Add(-ago), MCPID: 42}
	}
	launchers := []launcher.Launcher{team, rev, keyed, builder}
	starts := []launcher.Start{
		start("s-aa01", "l-team", launcher.RoleReviewer, 2*time.Hour),
		start("s-aa02", "l-rev", launcher.RoleReviewer, 3*time.Hour),
		start("s-aa03", "l-rev", launcher.RoleReviewer, 2*time.Hour),
		start("s-aa04", "l-key", launcher.RoleReviewer, 2*time.Hour),
		start("s-aa05", "l-build", launcher.RoleBuilder, 2*time.Hour),
	}
	ev := func(kind, agent string, ago time.Duration) {
		app.Events.Add(events.Event{At: now.Add(-ago), Repo: "acme/app", Kind: kind, PR: 7, Agent: agent, MakerID: 42})
	}
	ev(events.ApproveRefused, "octo/reviewer-s-aa01", time.Hour)   // the builders' account
	ev(events.ApproveRefused, "octo/reviewer-s-aa02", 2*time.Hour) // refused…
	ev(events.Approved, "reviewer-s-aa03", time.Hour)              // …then its next run approved with a key
	ev(events.Approved, "reviewer-s-aa04", time.Hour)              // approves with a key, calls in through the connector
	ev(events.ApproveRefused, "octo/builder-s-aa05", time.Hour)    // a builder start
	ev(events.ApproveRefused, "octo/reviewer", time.Hour)          // no start ID
	// A run refused through the connector before it was handed a head
	// with its key (the key approves, the connector does the rest).
	starts = append(starts, start("s-aa06", "l-mixed", launcher.RoleReviewer, time.Hour))
	launchers = append(launchers, launcher.Launcher{ID: "l-mixed", Repo: "acme/app", Role: launcher.RoleReviewer})
	ev(events.ApproveRefused, "octo/reviewer-s-aa06", 50*time.Minute)
	app.Events.Add(events.Event{At: now.Add(-40 * time.Minute), Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 7, Agent: "reviewer-s-aa06", Detail: "abc s-aa06"})
	// A refusal of another account than the one the start called in as
	// (a borrowed start ID) holds nothing.
	starts = append(starts, start("s-aa07", "l-other", launcher.RoleReviewer, time.Hour))
	launchers = append(launchers, launcher.Launcher{ID: "l-other", Repo: "acme/app", Role: launcher.RoleReviewer})
	app.Events.Add(events.Event{At: now.Add(-50 * time.Minute), Repo: "acme/app", Kind: events.ApproveRefused, PR: 7, Agent: "mallory/reviewer-s-aa07", MakerID: 99})
	// A start the dispatcher made for a waiting head (its hand-out, no
	// agent yet), then refused through the connector: named.
	starts = append(starts, start("s-aa08", "l-disp", launcher.RoleReviewer, time.Hour))
	launchers = append(launchers, launcher.Launcher{ID: "l-disp", Repo: "acme/app", Role: launcher.RoleReviewer})
	app.Events.Add(dispatch.HandoutEvent("acme/app", dispatch.Handout{PR: 7, Head: "abc", StartID: "s-aa08", At: now.Add(-time.Hour - time.Minute)}))
	ev(events.ApproveRefused, "octo/reviewer-s-aa08", 50*time.Minute)
	// Another account handed a head, or approving, under the refused run's
	// public name clears nothing (#2015); the start's own account does.
	starts = append(starts, start("s-aa09", "l-borrow", launcher.RoleReviewer, time.Hour), start("s-aa10", "l-own", launcher.RoleReviewer, time.Hour))
	launchers = append(launchers, launcher.Launcher{ID: "l-borrow", Repo: "acme/app", Role: launcher.RoleReviewer}, launcher.Launcher{ID: "l-own", Repo: "acme/app", Role: launcher.RoleReviewer})
	ev(events.ApproveRefused, "octo/reviewer-s-aa09", 50*time.Minute)
	app.Events.Add(events.Event{At: now.Add(-40 * time.Minute), Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 7, Agent: "mallory/reviewer-s-aa09", Detail: "abc s-aa09", Holder: "account:99"})
	app.Events.Add(events.Event{At: now.Add(-40 * time.Minute), Repo: "acme/app", Kind: events.Approved, PR: 7, Agent: "mallory/reviewer-s-aa09", Detail: "abc", Holder: "account:99"})
	ev(events.ApproveRefused, "octo/reviewer-s-aa10", 50*time.Minute)
	app.Events.Add(events.Event{At: now.Add(-40 * time.Minute), Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 7, Agent: "octo/reviewer-s-aa10", Detail: "abc s-aa10", Holder: "account:42"})
	// Nor does an access key that isn't the start's own worker key (a
	// builder's key, another start's key) under its name.
	app.Events.Add(events.Event{At: now.Add(-40 * time.Minute), Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 7, Agent: "x/reviewer-s-aa09", Detail: "abc s-aa09", Holder: "foreign-nonce"})
	app.Events.Add(events.Event{At: now.Add(-40 * time.Minute), Repo: "acme/app", Kind: events.Approved, PR: 7, Agent: "x/reviewer-s-aa09", Detail: "abc", Holder: "foreign-nonce"})
	// The worker key a start was answered to clears it, by its nonce or,
	// in a setup group, by the group its start keys count as.
	if err := app.Issued.Add(agenttoken.Claims{Nonce: "w-grouped", Kind: agenttoken.KindWorker, Role: agenttoken.RoleBuilder, Repos: []string{"acme/app"}, Group: "grp-1", Issued: now.Add(-5 * time.Hour).Unix(), Expires: now.Add(time.Hour).Unix()}, now); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ id, worker, holder string }{{"s-aa11", "w-plain", "w-plain"}, {"s-aa12", "w-grouped", "grp-1"}} {
		st := start(c.id, "l-worker", launcher.RoleReviewer, time.Hour)
		st.Holder = c.worker
		starts = append(starts, st)
		ev(events.ApproveRefused, "octo/reviewer-"+c.id, 50*time.Minute)
		app.Events.Add(events.Event{At: now.Add(-40 * time.Minute), Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 7, Agent: "reviewer-" + c.id, Detail: "abc " + c.id, Holder: c.holder})
	}
	launchers = append(launchers, launcher.Launcher{ID: "l-worker", Repo: "acme/app", Role: launcher.RoleReviewer})
	got := app.heldNoRetry(context.Background(), "acme/app", launchers, starts)
	if len(got) != 3 || got["l-team"] == "" || got["l-disp"] == "" || got["l-borrow"] == "" {
		t.Fatalf("named %v, want l-team, l-disp and l-borrow", got)
	}
	// Without their starts among the recent ones, nothing is named.
	if got := app.heldNoRetry(context.Background(), "acme/app", launchers, starts[1:len(starts)-5]); len(got) != 0 {
		t.Fatalf("named %v without the starts", got)
	}
	// Editing a launcher (its tier) or resuming it clears its hold: the
	// refused start was made before (#2016). Pausing it doesn't, nor does
	// another launcher's resume.
	for _, e := range []events.Event{
		{Kind: events.LauncherResumed, Detail: describe(team)},
		{Kind: events.LauncherTierChanged, Detail: describe(launcher.Launcher{ID: "l-disp", Kind: "webhook"}) + ": now strong"},
		{Kind: events.LauncherPaused, Detail: describe(launcher.Launcher{ID: "l-borrow"})},
		{Kind: events.LauncherResumed, Detail: describe(launcher.Launcher{ID: "l-borrowed"})},
	} {
		e.At, e.Repo = now.Add(-10*time.Minute), "acme/app"
		app.Events.Add(e)
	}
	if got := app.heldNoRetry(context.Background(), "acme/app", launchers, starts); len(got) != 1 || got["l-borrow"] == "" {
		t.Fatalf("after l-team was resumed and l-disp edited: named %v, want only l-borrow", got)
	}
	// A start made after the resume and refused holds it again.
	starts = append(starts, start("s-aa13", "l-team", launcher.RoleReviewer, 5*time.Minute))
	ev(events.ApproveRefused, "octo/reviewer-s-aa13", 4*time.Minute)
	if got := app.heldNoRetry(context.Background(), "acme/app", launchers, starts); len(got) != 2 || got["l-team"] == "" || got["l-borrow"] == "" {
		t.Fatalf("after a newer refused start: named %v, want l-team and l-borrow", got)
	}
	// A key for another repository, a builder's key, or a key that itself
	// claimed tasks in the repository (so its approvals can't count,
	// #2016) changes nothing; one for this repository that can review
	// lifts it, though it was made before the refusals.
	app.KeyClaimed = func(_ context.Context, _, nonce string) (bool, error) { return nonce == "nonce-2", nil }
	keys := []agenttoken.Claims{
		{Repo: "acme/other"},
		{Repo: "acme/app", Role: agenttoken.RoleBuilder},
		{Repo: "acme/app", Role: agenttoken.RoleReviewer},
		{Repo: "acme/app", Role: agenttoken.RoleReviewer},
	}
	for i, c := range keys {
		c.Nonce, c.Issued, c.Expires = fmt.Sprintf("nonce-%d", i), now.Add(-5*time.Hour).Unix(), now.Add(time.Hour).Unix()
		if err := app.Issued.Add(c, now); err != nil {
			t.Fatal(err)
		}
		got := app.heldNoRetry(context.Background(), "acme/app", launchers, starts)
		if want := i < 3; (got["l-team"] != "") != want || (got["l-borrow"] != "") != want {
			t.Fatalf("after a key %+v: named %v", c, got)
		}
	}
}

// A connector approval refused for the account rule is recorded once per
// reviewer start and pull request (#1901), and names the run's launcher.
// Names that carry no reviewer start of the account's own record nothing,
// so they can't fill the events kept longer (#2015).
func TestApproveRefusedRecorded(t *testing.T) {
	t.Parallel()
	_, app, _ := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Launch.Store = &fakeLaunchers{saved: map[string]launcher.Launcher{}, starts: []launcher.Start{
		{ID: "s-ab01", Repo: "acme/app", LauncherID: "l-team", Role: launcher.RoleReviewer, At: time.Now(), MCPLogin: "octo", MCPID: 1},
		{ID: "s-ab02", Repo: "acme/app", LauncherID: "l-team", Role: launcher.RoleBuilder, At: time.Now(), MCPID: 1},
		{ID: "s-ab03", Repo: "acme/app", LauncherID: "l-team", Role: launcher.RoleReviewer, At: time.Now(), MCPID: 2},
	}}
	app.Events.Add(events.Event{At: time.Now(), Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/builder", Task: "#5", MakerID: 1})
	// Made-up names: none, an unknown start, a builder start, another
	// account's reviewer start.
	for _, name := range []string{"octo/reviewer", "octo/x-1", "octo/reviewer-s-ffff", "octo/reviewer-s-ab02", "octo/reviewer-s-ab03"} {
		if _, err := app.approve(connectorCtx("octo", 1), "acme/app", 42, name, "abc123"); err != errAccountClaimed {
			t.Fatalf("approve as %s: %v", name, err)
		}
	}
	for _, e := range app.Events.KeptLonger("acme/app") {
		if e.Kind == events.ApproveRefused {
			t.Fatalf("recorded for a made-up name: %+v", e)
		}
	}
	// The run itself, twice, and under another name with its start ID:
	// recorded once.
	for _, name := range []string{"octo/reviewer-s-ab01", "octo/reviewer-s-ab01", "octo/other-s-ab01"} {
		if _, err := app.approve(connectorCtx("octo", 1), "acme/app", 42, name, "abc123"); err != errAccountClaimed {
			t.Fatalf("approve: %v", err)
		}
	}
	var refused []events.Event
	for _, e := range app.Events.KeptLonger("acme/app") {
		if e.Kind == events.ApproveRefused {
			refused = append(refused, e)
		}
	}
	if len(refused) != 1 || refused[0].PR != 42 || refused[0].Agent != "octo/reviewer-s-ab01" || refused[0].MakerID != 1 {
		t.Fatalf("recorded %+v", refused)
	}
	for _, e := range app.Events.Recent("acme/app", 100) {
		if e.Kind == events.ApproveRefused {
			t.Fatal("shown among the newest events")
		}
	}
	l := launcher.Launcher{ID: "l-team", Repo: "acme/app", Role: launcher.RoleReviewer}
	st := launcher.Start{ID: "s-ab01", Repo: "acme/app", LauncherID: "l-team", Role: launcher.RoleReviewer, At: time.Now(), MCPID: 1}
	if got := app.ReviewersCantApprove(context.Background(), "acme/app", []launcher.Launcher{l}, []launcher.Start{st}); got["l-team"] == "" {
		t.Fatalf("named %v", got)
	}
	// Another account (that never claimed a task) can't approve under the
	// run's public name: the start is another account's (#2115).
	if _, err := app.approve(connectorCtx("mallory", 2), "acme/app", 42, "mallory/reviewer-s-ab01", "abc123"); err == nil || !strings.Contains(err.Error(), "another account's run") {
		t.Fatalf("another account under the run's name: %v, want refused", err)
	}
	// Under its own name its approval is taken and records the account it
	// came through, so it clears no hold (#2015).
	if _, err := app.approve(connectorCtx("mallory", 2), "acme/app", 42, "mallory/reviewer", "abc123"); err != nil {
		t.Fatalf("another account: %v", err)
	}
	var approved []events.Event
	for _, e := range app.Events.Recent("acme/app", 100) {
		if e.Kind == events.Approved {
			approved = append(approved, e)
		}
	}
	if len(approved) != 1 || approved[0].Holder != lease.AccountHolder(2) {
		t.Fatalf("approved events %+v, want one with holder %s", approved, lease.AccountHolder(2))
	}
	if got := app.ReviewersCantApprove(context.Background(), "acme/app", []launcher.Launcher{l}, []launcher.Start{st}); got["l-team"] == "" {
		t.Fatalf("another account's approval cleared the hold: named %v", got)
	}
}

// A reviewer launcher is named only when its start was tied to the
// refused account by a real call-in, which needs the launcher's runs_as
// to be that account (#1901). A reviewer-only launcher without runs_as
// keeps no account on its starts (start IDs are public, so a call-in
// naming one ties nothing), so it isn't held: its reviewers keep being
// started and refused, as docs/launchers/README.md says.
func TestReviewersCantApproveNeedsRunsAs(t *testing.T) {
	t.Parallel()
	_, app := connectorApp(t, "write")
	gh, client := newAccountsHost(t)
	app.GitHub = client
	db := runsAsLaunchers{idLaunchers{&fakeLaunchers{saved: map[string]launcher.Launcher{}}}}
	app.Launch.Store = db
	now := time.Now()
	app.Now = func() time.Time { return now }
	withRunsAs := launcher.Launcher{ID: "l-runs", Repo: "acme/app", Role: launcher.RoleReviewer, RunsAs: "octo", RunsAsID: 42}
	without := launcher.Launcher{ID: "l-none", Repo: "acme/app", Role: launcher.RoleReviewer}
	db.saved[withRunsAs.ID], db.saved[without.ID] = withRunsAs, without
	reviewerStart := func(id, launcherID string) launcher.Start {
		st := sentStart("acme/app", id, launcherID, now.Add(-time.Hour))
		st.Role = launcher.RoleReviewer
		return st
	}
	db.starts = []launcher.Start{reviewerStart("s-0000eeee55", "l-runs"), reviewerStart("s-0000ffff66", "l-none")}
	gh.set("octo", 42, false)
	for _, id := range []string{"s-0000eeee55", "s-0000ffff66"} {
		app.saveCallIn(callIn{repo: "acme/app", startID: id, at: now.Add(-50 * time.Minute), login: "octo", id: 42, mark: id + "\x00octo"})
		// Both runs are refused through the builders' account.
		app.Events.Add(events.Event{At: now.Add(-40 * time.Minute), Repo: "acme/app", Kind: events.ApproveRefused, PR: 7, Agent: "octo/reviewer-" + id, MakerID: 42})
	}
	if st := db.start("acme/app", "s-0000ffff66"); st.CalledIn.IsZero() || st.MCPID != 0 {
		t.Fatalf("start without runs_as: called in %v, account %d; want called in, no account", st.CalledIn, st.MCPID)
	}
	starts := []launcher.Start{db.start("acme/app", "s-0000eeee55"), db.start("acme/app", "s-0000ffff66")}
	got := app.heldNoRetry(context.Background(), "acme/app", []launcher.Launcher{withRunsAs, without}, starts)
	if len(got) != 1 || got["l-runs"] == "" {
		t.Fatalf("named %v, want only l-runs (the launcher without runs_as isn't held)", got)
	}
}

// The Setup page's kept answers belong to their Server (#2016): one
// server's answer isn't another's, and they go away with it.
func TestSameAccountMemoPerServer(t *testing.T) {
	t.Parallel()
	one, _, _ := launcherServer(t)
	two, _, _ := launcherServer(t)
	if _, _, held := one.reviewersHeldRow(context.Background(), "acme/app"); held {
		t.Fatal("held without a refusal")
	}
	if _, ok := one.sameAccount.reads.Get("acme/app"); !ok {
		t.Fatal("the answer wasn't kept on its server")
	}
	if two.sameAccount.reads != nil && two.sameAccount.reads.Len() != 0 {
		t.Fatalf("another server kept %d", two.sameAccount.reads.Len())
	}
}

// #2948: a reviewer launcher without runs_as keeps no account with its
// starts, so a start is tied to its run by the account that took it
// through start_info (launcher.Start.BoundTo). Two refused runs in a row
// hold the launcher, one doesn't; a refusal or hand-out by another account
// under the run's public name neither holds nor clears it (#2015); the
// run's own account handed a head clears it; a resume or a reviewer key
// lifts it. A launcher with runs_as whose runs took their start as another
// account (#2440) is held as before: not at all.
func TestReviewersCantApproveBoundWithoutRunsAs(t *testing.T) {
	t.Parallel()
	app, _, _ := launcherServer(t)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	none := launcher.Launcher{ID: "l-none", Repo: "acme/app", Role: launcher.RoleReviewer}
	runs := launcher.Launcher{ID: "l-runs", Repo: "acme/app", Role: launcher.RoleReviewer, RunsAs: "octo", RunsAsID: 7}
	borrowed := launcher.Launcher{ID: "l-borrowed", Repo: "acme/app", Role: launcher.RoleReviewer}
	launchers := []launcher.Launcher{none, runs, borrowed}
	start := func(id, lid string, ago time.Duration) launcher.Start {
		return launcher.Start{ID: id, Repo: "acme/app", LauncherID: lid, Role: launcher.RoleReviewer, At: now.Add(-ago), CalledIn: now.Add(-ago),
			BoundTo: lease.AccountHolder(42)}
	}
	refuse := func(agent string, maker int64, ago time.Duration) {
		app.Events.Add(events.Event{At: now.Add(-ago), Repo: "acme/app", Kind: events.ApproveRefused, PR: 7, Agent: agent, MakerID: maker})
	}
	starts := []launcher.Start{
		start("s-00000b0001", "l-none", 3*time.Hour), start("s-00000b0002", "l-none", 2*time.Hour),
		start("s-00000b0003", "l-runs", 3*time.Hour), start("s-00000b0004", "l-runs", 2*time.Hour),
		start("s-00000b0005", "l-borrowed", 3*time.Hour), start("s-00000b0006", "l-borrowed", 2*time.Hour),
	}
	refuse("octo/reviewer-s-00000b0001", 42, 170*time.Minute)
	refuse("octo/reviewer-s-00000b0003", 42, 170*time.Minute)
	refuse("octo/reviewer-s-00000b0004", 42, 110*time.Minute)
	// Another account refused under l-borrowed's runs' public names.
	refuse("mallory/reviewer-s-00000b0005", 99, 170*time.Minute)
	refuse("mallory/reviewer-s-00000b0006", 99, 110*time.Minute)
	if got := app.heldNoRetry(context.Background(), "acme/app", launchers, starts); len(got) != 0 {
		t.Fatalf("after one refused run: named %v, want none", got)
	}
	refuse("octo/reviewer-s-00000b0002", 42, 110*time.Minute)
	got := app.heldNoRetry(context.Background(), "acme/app", launchers, starts)
	if len(got) != 1 || got["l-none"] != dispatch.CantApproveSameAccount {
		t.Fatalf("after two refused runs in a row: named %v, want only l-none (same account)", got)
	}
	// A start taken by no one through the connector holds nothing.
	unbound := slices.Clone(starts)
	unbound[0].BoundTo, unbound[1].BoundTo = "", "token:n-1"
	if got := app.heldNoRetry(context.Background(), "acme/app", launchers, unbound); len(got) != 0 {
		t.Fatalf("starts not taken through the connector: named %v", got)
	}
	// Another account handed a head under the newest run's name clears
	// nothing; the run's own account does.
	app.Events.Add(events.Event{At: now.Add(-100 * time.Minute), Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 7, Agent: "mallory/reviewer-s-00000b0002", Detail: "abc s-00000b0002", Holder: lease.AccountHolder(99)})
	if got := app.heldNoRetry(context.Background(), "acme/app", launchers, starts); got["l-none"] == "" {
		t.Fatalf("another account's hand-out cleared the hold: %v", got)
	}
	cleared := slices.Clone(starts)
	cleared = append(cleared, start("s-00000b0007", "l-none", time.Hour))
	refuse("octo/reviewer-s-00000b0007", 42, 50*time.Minute)
	app.Events.Add(events.Event{At: now.Add(-40 * time.Minute), Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 8, Agent: "octo/reviewer-s-00000b0007", Detail: "abc s-00000b0007", Holder: lease.AccountHolder(42)})
	if got := app.heldNoRetry(context.Background(), "acme/app", launchers, cleared); len(got) != 0 {
		t.Fatalf("after the newest run was handed a head: named %v", got)
	}
	// Resuming the launcher lifts the hold; two more refused runs after it
	// bring it back.
	app.Events.Add(events.Event{At: now.Add(-90 * time.Minute), Repo: "acme/app", Kind: events.LauncherResumed, Launcher: "l-none", Detail: describe(none)})
	if got := app.heldNoRetry(context.Background(), "acme/app", launchers, starts); len(got) != 0 {
		t.Fatalf("after a resume: named %v", got)
	}
	again := append(slices.Clone(starts), start("s-00000b0008", "l-none", 80*time.Minute))
	refuse("octo/reviewer-s-00000b0008", 42, 70*time.Minute)
	if got := app.heldNoRetry(context.Background(), "acme/app", launchers, again); len(got) != 0 {
		t.Fatalf("one refused run after the resume: named %v", got)
	}
	again = append(again, start("s-00000b0009", "l-none", 60*time.Minute))
	refuse("octo/reviewer-s-00000b0009", 42, 50*time.Minute)
	if got := app.heldNoRetry(context.Background(), "acme/app", launchers, again); got["l-none"] == "" {
		t.Fatalf("two refused runs after the resume: named %v, want l-none", got)
	}
	// A reviewer key whose approvals can count lifts it.
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	if err := app.Issued.Add(agenttoken.Claims{Nonce: "n-rev", Repo: "acme/app", Role: agenttoken.RoleReviewer, Issued: now.Add(-time.Hour).Unix(), Expires: now.Add(time.Hour).Unix()}, now); err != nil {
		t.Fatal(err)
	}
	if got := app.heldNoRetry(context.Background(), "acme/app", launchers, again); len(got) != 0 {
		t.Fatalf("with a reviewer key: named %v", got)
	}
}

// The same-account Setup row names the held launcher's login and tier, the
// first by ID, and leaves them out when they are unknown.
func TestReviewerAccountRowWords(t *testing.T) {
	t.Parallel()
	held := map[string]dispatch.CantApprove{"l-b": dispatch.CantApproveSameAccount, "l-a": dispatch.CantApproveSameAccount}
	ls := []launcher.Launcher{
		{ID: "l-b", Role: launcher.RoleReviewer, RunsAs: "other", Tier: "light"},
		{ID: "l-a", Role: launcher.RoleReviewer, RunsAs: " octo ", Tier: "strong"},
		{ID: "l-c", Role: launcher.RoleReviewer, RunsAs: "third"},
	}
	login, tier := heldSameAccount(held, ls)
	if login != "octo" || tier != "strong" {
		t.Fatalf("got %q %q", login, tier)
	}
	row := reviewerAccountRow(login, tier)
	want := "Reviewers run as octo, the same account as builders, so pull requests that need 2 reviewer agents never get them. Pick another account for Reviewer · strong."
	if row.Title != "Make reviewer approvals count" || row.Detail != want {
		t.Fatalf("row: %q / %q", row.Title, row.Detail)
	}
	if got := reviewerAccountRow("", "").Detail; got != "Reviewers run as the same account as builders, so pull requests that need 2 reviewer agents never get them. Pick another account for Reviewer." {
		t.Fatalf("unknown login and tier: %q", got)
	}
	if l, tr := heldSameAccount(nil, ls); l != "" || tr != "" {
		t.Fatalf("nothing held: %q %q", l, tr)
	}
}

// #3931: a change to one connection can make another reviewer connection
// count as another reviewer: a builder moving off the reviewer's account,
// or dropping its builder role. That reviewer is listed under "Looser:";
// a change that makes no reviewer count lists nothing.
func TestConnLooserOtherReviewers(t *testing.T) {
	t.Parallel()
	b := launcher.Launcher{ID: "l-b", Role: launcher.RoleBuilder, Tier: "standard", RunsAs: "octo"}
	r := launcher.Launcher{ID: "l-r", Role: launcher.RoleReviewer, Tier: "standard", RunsAs: "octo"}
	m := launcher.Launcher{ID: "l-m", Role: launcher.RoleReviewer, Tier: "strong", RunsAs: "mona"}
	with := func(l launcher.Launcher, f func(*launcher.Launcher)) launcher.Launcher { f(&l); return l }
	other := `Reviewer approvals from "Reviewer · standard" now count as another reviewer: it runs as octo`
	for name, c := range map[string]struct {
		all      []launcher.Launcher
		was, now launcher.Launcher
		want     []string
	}{
		"a builder moves off the reviewer's account": {[]launcher.Launcher{b, r}, b, with(b, func(l *launcher.Launcher) { l.RunsAs = "mona" }),
			[]string{other + ", builders run as mona."}},
		"a builder drops its builder role": {[]launcher.Launcher{b, r}, b, with(b, func(l *launcher.Launcher) { l.Role = launcher.RolePlanner }),
			[]string{"It starts the planner too.", other + "."}},
		"a builder becomes a reviewer": {[]launcher.Launcher{b, r}, b, with(b, func(l *launcher.Launcher) { l.Role = launcher.RoleReviewer }),
			[]string{"It starts reviewers too.", "Reviewer approvals from this connection now count as another reviewer: it runs as octo.", other + "."}},
		"another builder still runs as the reviewer's account": {[]launcher.Launcher{b, with(b, func(l *launcher.Launcher) { l.ID = "l-b2" }), r},
			b, with(b, func(l *launcher.Launcher) { l.RunsAs = "mona" }), nil},
		"a builder moves to the reviewer's account": {[]launcher.Launcher{with(b, func(l *launcher.Launcher) { l.RunsAs = "mona" }), r},
			with(b, func(l *launcher.Launcher) { l.RunsAs = "mona" }), b, nil},
		"a reviewer moves to the builders' account":          {[]launcher.Launcher{b, m}, m, with(m, func(l *launcher.Launcher) { l.RunsAs = "octo" }), nil},
		"a builder moves onto a counting reviewer's account": {[]launcher.Launcher{b, m}, b, with(b, func(l *launcher.Launcher) { l.RunsAs = "mona" }), nil},
	} {
		got := connLooser(c.was, c.now, c.all)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
