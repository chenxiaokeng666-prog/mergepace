package route

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/lease"
)

func TestHeldTaskRenewsWhileHostIsDown(t *testing.T) {
	f := baseFake()
	r := newRouter(t, f)
	r.CacheFor = -1 // no snapshot cache
	first, err := r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil || first.Status != Assigned {
		t.Fatalf("first ask: %+v %v", first, err)
	}
	f.down = true
	again, err := r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil || again.Lease == nil || again.Lease.ID != first.Lease.ID {
		t.Fatalf("held task not renewed while the host is down: %+v %v", again, err)
	}
	var he *HostError
	if _, err := r.Next(context.Background(), "acme/app", "builder-2"); !errors.As(err, &he) {
		t.Fatalf("a new agent should get a host error, got %v", err)
	}
}

// next_task, renewing a held task, names its own pull request from the
// recent read of open pull requests (never a fork's or the default
// branch's).
func TestNextRenewalNamesOwnPull(t *testing.T) {
	d := ownFake()
	addStrangers(d)
	r := newRouter(t, d)
	ctx := context.Background()
	if res, _ := r.Claim(ctx, "acme/app", "octo/builder-b", "#35", []string{"internal/web/merge_test.go"}); res.Status != Assigned {
		t.Fatalf("claim: %+v", res)
	}
	res, err := r.Next(ctx, "acme/app", "octo/builder-b")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Task == nil || res.Task.Ref != "#35" || res.Own == nil || res.Own.Number != 36 {
		t.Fatalf("got %+v own %+v, want the renewal naming #36", res, res.Own)
	}
}

func TestClaimTakeOverSameOwner(t *testing.T) {
	d := ownFake()
	r := newRouter(t, d)
	var events []string
	ctx := context.Background()
	var granted lease.Lease
	r.Leases.OnEvent = func(kind string, l lease.Lease) {
		events = append(events, kind+" "+l.Agent)
		if kind == "granted" {
			granted = l
		}
	}
	// builder-a was last heard from 80 minutes ago: with the default
	// 120-minute claim it was told to renew every 60, so it has missed a
	// renewal by more than 15 minutes and gone quiet.
	old, err := r.Leases.Grant("acme/app", "octo/builder-a", "#35", []string{"internal/web/merge.go", "internal/web/approve.go"}, r.mustTTL("acme/app"), now.Add(-80*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	events = nil

	res, err := r.Claim(ctx, "acme/app", "octo/builder-b", "#35", []string{"internal/web/merge.go", "docs/merge-rules.md"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Lease == nil {
		t.Fatalf("got %+v, want assigned", res)
	}
	if !strings.Contains(res.Reason, "taken over from octo/builder-a, which had gone quiet (last news 80 min ago)") || res.Lease.From != "octo/builder-a" {
		t.Fatalf("reason %q, from %q", res.Reason, res.Lease.From)
	}
	if res.Lease.FromQuiet != 80*time.Minute {
		t.Fatalf("from quiet = %v, want 80m", res.Lease.FromQuiet)
	}
	if granted.From != "octo/builder-a" || granted.FromQuiet != 80*time.Minute {
		t.Fatalf("granted event = %+v, want it to carry From and FromQuiet", granted)
	}
	want := []string{"internal/web/merge.go", "docs/merge-rules.md", "internal/web/approve.go"}
	if !reflect.DeepEqual(res.Lease.Paths, want) || !reflect.DeepEqual(res.Task.Paths, want) {
		t.Fatalf("paths = %v, want %v", res.Lease.Paths, want)
	}
	if _, ok := r.Leases.Get(old.ID, now); ok {
		t.Fatal("the old session's claim should have ended")
	}
	if got := r.Leases.Active("acme/app", now); len(got) != 1 || got[0].Agent != "octo/builder-b" {
		t.Fatalf("active = %+v", got)
	}
	if strings.Join(events, "|") != "taken_over octo/builder-a|granted octo/builder-b" {
		t.Fatalf("events = %q", events)
	}
}

func TestClaimTakeOverShortClaim(t *testing.T) {
	// The quiet limit is a missed renewal plus 15 minutes: 25 minutes for
	// a 20-minute claim (renewed every 10), 35 for a 40-minute one
	// (renewed every 20).
	for _, c := range []struct {
		ttl   int
		quiet time.Duration
		want  string
		from  string
	}{
		{20, 19 * time.Minute, Conflict, ""},               // still working (the old 15-minute rule took it)
		{20, 26 * time.Minute, Assigned, ""},               // its claim had already ended: a plain grant
		{40, 34 * time.Minute, Conflict, ""},               // renewal missed by less than 15 minutes
		{40, 36 * time.Minute, Assigned, "octo/builder-a"}, // gone quiet: taken over
	} {
		d := ownFake()
		r := newRouter(t, d)
		r.Config.Leases.TTLMinutes = c.ttl
		r.Leases.Grant("acme/app", "octo/builder-a", "#35", nil, r.mustTTL("acme/app"), now.Add(-c.quiet))
		res, err := r.Claim(context.Background(), "acme/app", "octo/builder-b", "#35", []string{"internal/web/merge.go"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != c.want || (res.Lease != nil && res.Lease.From != c.from) {
			t.Fatalf("%d-min claim quiet %v: got %+v, want %s from %q", c.ttl, c.quiet, res, c.want, c.from)
		}
		// Nothing taken over (the old claim had ended): a plain grant, not
		// "taken over from , whose claim…".
		if res.Status == Assigned && c.from == "" && res.Reason != "Claim granted." {
			t.Fatalf("%d-min claim quiet %v: reason %q, want \"Claim granted.\"", c.ttl, c.quiet, res.Reason)
		}
	}
}

func TestQuietFor(t *testing.T) {
	// A missed renewal (renewText's interval: half the claim, at least
	// 5 minutes) plus 15 minutes.
	for _, c := range []struct{ ttl, want int }{{120, 75}, {20, 25}, {6, 20}, {1, 20}} {
		r := newRouter(t, baseFake())
		r.Config.Leases.TTLMinutes = c.ttl
		if got := quietFor(r.mustTTL("acme/app")); got != time.Duration(c.want)*time.Minute {
			t.Fatalf("claim of %d min: quiet limit %v, want %d min", c.ttl, got, c.want)
		}
	}
}

func TestClaimTakeOverRefusedForAnotherOwner(t *testing.T) {
	d := ownFake()
	r := newRouter(t, d)
	old, _ := r.Leases.Grant("acme/app", "octo/builder-a", "#35", nil, time.Hour, now)
	for _, agent := range []string{"rival/builder-b", "builder-b"} {
		res, err := r.Claim(context.Background(), "acme/app", agent, "#35", []string{"internal/web/merge.go"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != Conflict || res.Lease != nil || !strings.Contains(res.Reason, "octo/builder-a") {
			t.Fatalf("%s got %+v, want a conflict", agent, res)
		}
	}
	if _, ok := r.Leases.Get(old.ID, now); !ok {
		t.Fatal("the other account's claim must stay")
	}
}

func TestClaimTakeOverSkipsPace(t *testing.T) {
	d := ownFake()
	d.recent = []github.PullRequest{merged(9), merged(10), merged(12)} // slow: no new agents
	r := newRouter(t, d)
	r.Config.Pace.MinAgents = 1
	r.Leases.Grant("acme/app", "octo/builder-a", "#35", nil, r.mustTTL("acme/app"), now.Add(-90*time.Minute)) // gone quiet
	if res, _ := r.Claim(context.Background(), "acme/app", "octo/builder-c", "#40", []string{"web/x.css"}); res.Status != Wait {
		t.Fatalf("got %+v, want a pace wait for a new task", res)
	}
	res, _ := r.Claim(context.Background(), "acme/app", "octo/builder-b", "#35", []string{"internal/web/merge.go"})
	if res.Status != Assigned {
		t.Fatalf("got %+v, want the takeover assigned (the agent count doesn't grow)", res)
	}
}

func TestClaimTakeOverRefusedWhileWorking(t *testing.T) {
	d := ownFake()
	r := newRouter(t, d)
	ttl := r.mustTTL("acme/app")
	ctx := context.Background()

	// Granted 5 minutes ago: still working.
	busy, _ := r.Leases.Grant("acme/app", "octo/builder-a", "#35", []string{"internal/web/merge.go"}, ttl, now.Add(-5*time.Minute))
	// Granted an hour ago but renewed 2 minutes ago: still working.
	renewed, _ := r.Leases.Grant("acme/app", "octo/builder-c", "#40", []string{"web/x.css"}, ttl, now.Add(-time.Hour))
	if _, err := r.Leases.Renew(renewed.ID, ttl, now.Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// Quiet for 20 minutes, but with a 120-minute claim it was told to
	// renew every 60: not due yet, so still working.
	notDue, _ := r.Leases.Grant("acme/app", "octo/builder-d", "#41", []string{"web/y.css"}, ttl, now.Add(-20*time.Minute))
	// Quiet for 74 minutes: a renewal missed by less than 15 minutes.
	late, _ := r.Leases.Grant("acme/app", "octo/builder-e", "#42", []string{"web/z.css"}, ttl, now.Add(-74*time.Minute))
	cases := []struct {
		task, holder string
		mins         int
	}{{"#35", "octo/builder-a", 5}, {"#40", "octo/builder-c", 2}, {"#41", "octo/builder-d", 20}, {"#42", "octo/builder-e", 74}}
	for _, c := range cases {
		res, err := r.Claim(ctx, "acme/app", "octo/builder-b", c.task, []string{"internal/web/merge.go"})
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("%s is still working on this task (last news %d min ago). Pick another task.", c.holder, c.mins)
		if res.Status != Conflict || res.Lease != nil || res.Reason != want {
			t.Fatalf("%s: got %+v, want a conflict saying %q", c.task, res, want)
		}
	}
	for _, id := range []string{busy.ID, renewed.ID, notDue.ID, late.ID} {
		if _, ok := r.Leases.Get(id, now); !ok {
			t.Fatal("a claim still in use was ended")
		}
	}
}

func TestClaimQuietClaimOfAnotherLoginIsRefused(t *testing.T) {
	d := ownFake()
	r := newRouter(t, d)
	// Quiet for an hour, but held by another login: never taken over.
	old, _ := r.Leases.Grant("acme/app", "rival/builder-x", "#35", []string{"internal/web/merge.go"}, r.mustTTL("acme/app"), now.Add(-time.Hour))
	res, err := r.Claim(context.Background(), "acme/app", "octo/builder-b", "#35", []string{"internal/web/merge.go"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Conflict || res.Lease != nil || !strings.HasPrefix(res.Reason, "Another agent (rival/builder-x) holds this task") {
		t.Fatalf("got %+v, want another login's claim refused", res)
	}
	if _, ok := r.Leases.Get(old.ID, now); !ok {
		t.Fatal("another login's claim was ended")
	}
}

// A claim a person made in their own name ("account:<id>") follows the
// account, not the login in front of its agent name (#390): after a rename
// the account takes over its own quiet claim, and whoever took the old
// login gets a conflict, with no second claim granted.
func TestClaimTakeOverFollowsTheAccount(t *testing.T) {
	quietClaim := func(r *Router) lease.Lease {
		old, err := r.Leases.GrantBy("acme/app", "octo/builder-a", lease.AccountHolder(1), "#35", []string{"internal/web/merge.go"}, r.mustTTL("acme/app"), now.Add(-80*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		return old
	}

	// Account 1, renamed from octo to octocat, takes over its own claim.
	r := newRouter(t, ownFake())
	old := quietClaim(r)
	res, err := r.Claim(WithHolder(context.Background(), lease.AccountHolder(1)), "acme/app", "octocat/builder-b", "#35", []string{"docs/merge-rules.md"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Lease == nil || res.Lease.From != "octo/builder-a" || res.Lease.Holder != lease.AccountHolder(1) {
		t.Fatalf("renamed account: got %+v, want its own quiet claim taken over", res)
	}
	if _, ok := r.Leases.Get(old.ID, now); ok {
		t.Fatal("renamed account: the old claim should have ended")
	}

	// Account 2 now has the login octo: its connector session, one of its
	// keys and a caller naming no holder all get a conflict.
	for _, h := range []string{lease.AccountHolder(2), "token:K", ""} {
		r := newRouter(t, ownFake())
		old := quietClaim(r)
		ctx := context.Background()
		if h != "" {
			ctx = WithHolder(ctx, h)
		}
		res, err := r.Claim(ctx, "acme/app", "octo/builder-b", "#35", []string{"docs/merge-rules.md"})
		if err != nil {
			t.Fatalf("holder %q: %v, want a conflict, not an error", h, err)
		}
		if res.Status != Conflict || res.Lease != nil || !strings.HasPrefix(res.Reason, "Another agent (octo/builder-a) holds this task") ||
			!strings.Contains(res.Reason, "Only a session of the same account can take it over") {
			t.Fatalf("holder %q: got %+v, want the other account's conflict", h, res)
		}
		if got := r.Leases.Active("acme/app", now); len(got) != 1 || got[0].ID != old.ID {
			t.Fatalf("holder %q: active = %+v, want only the old claim", h, got)
		}
	}
}

func TestTakeOverRefused(t *testing.T) {
	// TakeOver found the old claim renewed after Claim's own check.
	err := &lease.StillWorkingError{Agent: "octo/builder-a", LastNews: now.Add(-3 * time.Minute)}
	res, refused := takeOverRefused(fmt.Errorf("wrapped: %w", err), "#35", []string{"internal/web/merge.go"}, now)
	want := "octo/builder-a is still working on this task (last news 3 min ago). Pick another task."
	if !refused || res.Status != Conflict || res.Lease != nil || res.Reason != want ||
		res.Task == nil || res.Task.Ref != "#35" || len(res.Skipped) != 1 || res.Skipped[0].With != "octo/builder-a on #35" {
		t.Fatalf("got %+v (refused %v), want a conflict saying %q", res, refused, want)
	}
	// TakeOver found the claim is another account's (it changed after
	// Claim's own check).
	other := &lease.NotOwnerError{Agent: "octo/builder-a", Expires: time.Date(2026, 11, 6, 14, 5, 0, 0, time.UTC)}
	res, refused = takeOverRefused(fmt.Errorf("wrapped: %w", other), "#35", []string{"internal/web/merge.go"}, now)
	want = "Another agent (octo/builder-a) holds this task until 14:05 UTC. Only a session of the same account can take it over: pick another task, or try again after its claim ends."
	if !refused || res.Status != Conflict || res.Lease != nil || res.Reason != want ||
		res.Task == nil || res.Task.Ref != "#35" || len(res.Skipped) != 1 || res.Skipped[0].With != "octo/builder-a on #35" {
		t.Fatalf("got %+v (refused %v), want a conflict saying %q", res, refused, want)
	}
	for _, e := range []error{nil, errors.New("disk full")} {
		if _, refused := takeOverRefused(e, "#35", nil, now); refused {
			t.Fatalf("%v: refused, want it left to the caller", e)
		}
	}
}

func TestTakeOverReason(t *testing.T) {
	// Every old claim ended before TakeOver ran: nothing was taken over.
	if got := takeOverReason(lease.Lease{Agent: "octo/builder-b"}); got != "Claim granted." {
		t.Fatalf("no old claim: %q", got)
	}
	got := takeOverReason(lease.Lease{Agent: "octo/builder-b", From: "octo/builder-a", FromQuiet: 21*time.Minute + 30*time.Second})
	want := "Claim granted: taken over from octo/builder-a, which had gone quiet (last news 21 min ago). Its claim on this task has ended."
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// Claiming a held task again with more paths renews the claim and names
// the paths it didn't add, instead of dropping them without a word.
func TestClaimRenewNamesPathsNotAdded(t *testing.T) {
	r := newRouter(t, baseFake())
	ctx := context.Background()
	res, _ := r.Claim(ctx, "acme/app", "builder-1", "fix-css", []string{"web/src/app.css", "web/src/*.ts"})
	if res.Status != Assigned || res.Lease == nil {
		t.Fatalf("first claim: %+v", res)
	}
	id := res.Lease.ID
	// The same paths (or ones the claim's globs cover): plain renewal.
	res, _ = r.Claim(ctx, "acme/app", "builder-1", "fix-css", []string{"web/src/app.css", "web/src/main.ts"})
	if res.Status != Assigned || res.Reason != "Claim renewed." || res.Lease.ID != id {
		t.Fatalf("renewal with held paths: %+v", res)
	}
	// One more path: renewed, and the answer says it wasn't added.
	res, _ = r.Claim(ctx, "acme/app", "builder-1", "fix-css", []string{"web/src/app.css", "web/README.md", "web/README.md"})
	want := "Claim renewed. Not added: web/README.md (to change a claim's paths, release it and claim again)."
	if res.Status != Assigned || res.Reason != want || res.Lease.ID != id {
		t.Fatalf("renewal with an extra path: %+v, want reason %q", res, want)
	}
	if got := strings.Join(res.Lease.Paths, ","); got != "web/src/app.css,web/src/*.ts" {
		t.Fatalf("lease paths %q, want the claim's own", got)
	}
}

// A claim with no holder doesn't let keys sharing its agent name skip the
// pace check (#416): each new holder is a new agent.
func TestClaimHolderlessNameDoesNotSkipPace(t *testing.T) {
	r := newRouter(t, baseFake())
	r.Config.Pace.MinAgents = 2
	r.Config.Pace.MaxAgents = 2
	if _, err := r.Leases.Grant("acme/app", "builder-1", "old", []string{"old/**"}, r.mustTTL("acme/app"), now); err != nil {
		t.Fatal(err)
	}
	a := WithHolder(context.Background(), "token:A")
	b := WithHolder(context.Background(), "token:B")
	if res, err := r.Claim(a, "acme/app", "builder-1", "fix-a", []string{"a/**"}); err != nil || res.Status != Assigned {
		t.Fatalf("A's claim (2nd agent of 2): %+v %v", res, err)
	}
	res, err := r.Claim(b, "acme/app", "builder-1", "fix-b", []string{"b/**"})
	if err != nil || res.Status != Wait {
		t.Fatalf("B's claim (3rd agent, max_agents 2): %+v %v, want the pace check's wait", res, err)
	}
	if got := len(r.Leases.Active("acme/app", now)); got != 2 {
		t.Fatalf("%d claims active, want 2", got)
	}
	// A holds a claim, so its next claim adds no agent.
	if res, err := r.Claim(a, "acme/app", "builder-1", "fix-a2", []string{"a2/**"}); err != nil || res.Status != Assigned {
		t.Fatalf("A's second claim: %+v %v, want assigned (A already counts)", res, err)
	}
	// A caller with no holder holds the holder-less claim, as today.
	if res, err := r.Claim(context.Background(), "acme/app", "builder-1", "fix-c", []string{"c/**"}); err != nil || res.Status != Assigned {
		t.Fatalf("claim without a holder: %+v %v, want assigned (it holds the holder-less claim)", res, err)
	}

	// With max_agents 1, the holder-less claim already fills the only place.
	r = newRouter(t, baseFake())
	r.Config.Pace.MinAgents = 1
	r.Config.Pace.MaxAgents = 1
	if _, err := r.Leases.Grant("acme/app", "builder-1", "old", []string{"old/**"}, r.mustTTL("acme/app"), now); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"token:A", "token:B"} {
		if res, err := r.Claim(WithHolder(context.Background(), h), "acme/app", "builder-1", "fix-"+h, []string{h + "/**"}); err != nil || res.Status != Wait {
			t.Fatalf("claim as %s under max_agents 1: %+v %v, want the pace check's wait", h, res, err)
		}
	}

	// A caller with no holder doesn't hold a claim made by token:A under the
	// same name, so it is a new agent too.
	r = newRouter(t, baseFake())
	r.Config.Pace.MinAgents = 1
	r.Config.Pace.MaxAgents = 1
	if res, err := r.Claim(a, "acme/app", "builder-1", "fix-a", []string{"a/**"}); err != nil || res.Status != Assigned {
		t.Fatalf("A's claim (1st agent of 1): %+v %v", res, err)
	}
	if res, err := r.Claim(context.Background(), "acme/app", "builder-1", "fix-c", []string{"c/**"}); err != nil || res.Status != Wait {
		t.Fatalf("claim without a holder next to token:A's claim, max_agents 1: %+v %v, want the pace check's wait", res, err)
	}
}

// A later run takes over an earlier run's quiet claim across start IDs for
// names without an owner, when the same known holder made both (#78). Any
// news from the earlier run (lease.Store.Seen) keeps it working.
func TestClaimTakeOverAcrossStartIDs(t *testing.T) {
	d := ownFake()
	r := newRouter(t, d)
	ttl := r.mustTTL("acme/app")
	ctx := WithHolder(context.Background(), "shared")
	old, _ := r.Leases.GrantBy("acme/app", "builder-a-s-1111", "shared", "#35", []string{"internal/web/approve.go"}, ttl, now.Add(-100*time.Minute))
	// The earlier run asked something 10 minutes ago: still working.
	if n, _ := r.Leases.Seen("acme/app", "builder-a-s-1111", "shared", ttl, now.Add(-10*time.Minute)); n != 1 {
		t.Fatalf("seen changed %d claims, want 1", n)
	}
	res, err := r.Claim(ctx, "acme/app", "builder-a-s-2222", "#35", []string{"internal/web/merge.go"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Conflict || !strings.Contains(res.Reason, "builder-a-s-1111 is still working on this task (last news 10 min ago)") {
		t.Fatalf("got %+v, want still working", res)
	}
	// Another holder's run of the same name may not take it over.
	if res, _ := r.Claim(WithHolder(context.Background(), "token:x"), "acme/app", "builder-a-s-3333", "#35", []string{"internal/web/merge.go"}); res.Status != Conflict || res.Lease != nil {
		t.Fatalf("another holder: %+v, want a conflict", res)
	}

	// Quiet for 80 minutes: taken over.
	r2 := newRouter(t, ownFake())
	old, _ = r2.Leases.GrantBy("acme/app", "builder-a-s-1111", "shared", "#35", []string{"internal/web/approve.go"}, ttl, now.Add(-80*time.Minute))
	res, err = r2.Claim(ctx, "acme/app", "builder-a-s-2222", "#35", []string{"internal/web/merge.go"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Lease == nil || res.Lease.From != "builder-a-s-1111" {
		t.Fatalf("got %+v, want taken over from builder-a-s-1111", res)
	}
	if _, ok := r2.Leases.Get(old.ID, now); ok {
		t.Fatal("the earlier run's claim should have ended")
	}
}

// A claim with no holder (made before holders were kept) takes the holder
// of the first known caller that renews it, and from then on only that
// holder gets it back (#419). A claim that has a holder keeps it.
func TestHolderlessClaimTakesTheRenewersHolder(t *testing.T) {
	r := newRouter(t, baseFake())
	a := WithHolder(context.Background(), "token:A")
	b := WithHolder(context.Background(), "token:B")
	old, err := r.Leases.Grant("acme/app", "builder-1", "#35", []string{"internal/web/merge.go"}, r.mustTTL("acme/app"), now)
	if err != nil || old.Holder != "" {
		t.Fatalf("grant: %+v %v", old, err)
	}
	// A caller with no holder renews it as before, leaving it without one.
	if res, err := r.Next(context.Background(), "acme/app", "builder-1"); err != nil || res.Lease == nil || res.Lease.ID != old.ID || res.Lease.Holder != "" {
		t.Fatalf("next without a holder: %+v %v, want the claim renewed with no holder", res, err)
	}
	res, err := r.Next(a, "acme/app", "builder-1")
	if err != nil || res.Lease == nil || res.Lease.ID != old.ID || res.Lease.Holder != "token:A" {
		t.Fatalf("next as A: %+v %v, want the claim renewed and held by token:A", res, err)
	}
	if l, ok := r.Leases.Get(old.ID, now); !ok || l.Holder != "token:A" {
		t.Fatalf("stored claim %+v (ok %v), want holder token:A", l, ok)
	}
	// B can no longer renew it, by next_task, claim_task or its ID.
	r.Now = func() time.Time { return now.Add(time.Minute) }
	if res, _ := r.Next(b, "acme/app", "builder-1"); res.Lease != nil && res.Lease.ID == old.ID {
		t.Fatal("B got A's claim back after A renewed it")
	}
	if res, _ := r.Claim(b, "acme/app", "builder-1", "#35", []string{"internal/web/merge.go"}); res.Lease != nil && res.Lease.ID == old.ID {
		t.Fatalf("B claiming the task: %+v, want not A's claim", res)
	}
	if _, err := r.Leases.RenewBy(old.ID, "token:B", time.Hour, now.Add(time.Minute)); !errors.Is(err, lease.ErrNotFound) {
		t.Fatalf("RenewBy as B: %v, want ErrNotFound", err)
	}
	// A claim held by A keeps its holder however it is renewed.
	for _, ctx := range []context.Context{a, context.Background()} {
		res, err := r.Claim(ctx, "acme/app", "builder-1", "#35", []string{"internal/web/merge.go"})
		if err != nil || res.Lease == nil || res.Lease.ID != old.ID || res.Lease.Holder != "token:A" {
			t.Fatalf("claim again (%q): %+v %v, want A's claim renewed, holder token:A", HolderFrom(ctx), res, err)
		}
	}
}

// A task named after its branch (no issue) is taken while its pull request
// is open, and only then.
func TestTakenBranchNamedTask(t *testing.T) {
	r := newRouter(t, baseFake())
	snap := &snapshot{branch: "main", inFlight: []InFlight{{PR: 7, Branch: "fix-login", listed: true}}}
	if !r.taken("acme/app", snap, nil)["fix-login"] {
		t.Error("branch-named task not taken while its pull request is open")
	}
	if r.taken("acme/app", &snapshot{branch: "main"}, nil)["fix-login"] {
		t.Error("branch-named task taken with no open pull request")
	}
}

// A claim seen after its grant (Store.Seen moves Expires without touching
// Renewed) keeps its own length when renewed while the settings can't be
// read: measured from its last news, not from its grant (#1153).
func TestRouterRenewTTLAfterSeenWhileSettingsUnknown(t *testing.T) {
	r := newRouter(t, baseFake())
	granted := now.Add(-40 * time.Minute)
	if _, err := r.Leases.Grant("acme/app", "builder-1", "#10", []string{"api/**"}, 45*time.Minute, granted); err != nil {
		t.Fatal(err)
	}
	seenAt := granted.Add(30 * time.Minute)
	if n, err := r.Leases.Seen("acme/app", "builder-1", "", 45*time.Minute, seenAt); err != nil || n != 1 {
		t.Fatalf("seen: %d %v, want 1 claim", n, err)
	}
	active := r.Leases.Active("acme/app", now)
	if len(active) != 1 {
		t.Fatalf("%d claims active, want 1", len(active))
	}
	held := active[0]
	if !held.Expires.Equal(seenAt.Add(45 * time.Minute)) {
		t.Fatalf("expires %v, want 45m after it was seen", held.Expires)
	}
	r.ConfigFor = func(string) (config.Config, error) { return config.Config{}, errors.New("ID unknown") }
	if got := r.RenewTTL("acme/app", held); got != 45*time.Minute {
		t.Errorf("renewal after seen: %v, want the claim's own 45m", got)
	}
}
