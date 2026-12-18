package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/orglimits"
	"github.com/mergepace/mergepace/internal/usage"
)

// The keys' backend (#917): limits counted in the database, cancels and
// loss of admin written at once, and reads of what changed.
func TestKeysBackend(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	signer, _ := agenttoken.NewSigner("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	k := db.Keys()
	issued := func(c agenttoken.Claims) agenttoken.Issued {
		return agenttoken.Issued{Nonce: c.Nonce, Repo: c.Repo, By: c.By, Kind: c.Kind, Role: c.Role, Repos: c.Repos,
			Parent: c.Parent, MakerID: c.ID, Owned: c.Owned, Issued: time.Unix(c.Issued, 0).UTC(), Expires: time.Unix(c.Expires, 0).UTC()}
	}

	_, w, _ := signer.MakeWorker([]string{"Acme/App"}, agenttoken.RoleBuilder, "octo", 7, now)
	if err := k.Insert(ctx, issued(w), now); err != nil {
		t.Fatal(err)
	}
	if err := k.Insert(ctx, issued(w), now); err != nil {
		t.Fatalf("the same key again: %v", err)
	}
	var starts []string
	for i := 0; i < agenttoken.MaxLiveStarts; i++ {
		_, sc, _ := signer.MakeStart(w, "Acme/App", fmt.Sprintf("s-%d", i), now)
		if err := k.Insert(ctx, issued(sc), now); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		starts = append(starts, sc.Nonce)
	}
	_, over, _ := signer.MakeStart(w, "Acme/App", "s-over", now)
	if err := k.Insert(ctx, issued(over), now); !errors.Is(err, agenttoken.ErrTooManyStarts) {
		t.Fatalf("past the live start cap: %v", err)
	}
	// An ended start key frees its place (it still counts towards
	// MaxRecentStarts).
	if got, ok, err := k.Cancel(ctx, starts[0], "run ended", 0, now); err != nil || !ok || got.CancelledBy != "run ended" {
		t.Fatalf("cancel: %+v %v %v", got, ok, err)
	}
	if got, ok, err := k.Cancel(ctx, starts[0], "again", 0, now.Add(time.Minute)); err != nil || !ok || got.CancelledBy != "run ended" || !got.Cancelled.Equal(now) {
		t.Fatalf("a second cancel changed the first: %+v %v %v", got, ok, err)
	}
	if err := k.Insert(ctx, issued(over), now); err != nil {
		t.Fatalf("after one ended: %v", err)
	}
	if _, ok, err := k.Cancel(ctx, "nope", "x", 0, now); err != nil || ok {
		t.Fatalf("unknown key: %v %v", ok, err)
	}

	// Access keys: MaxPerRepo per repository, any case.
	for i := 0; i < agenttoken.MaxPerRepo; i++ {
		_, c, _ := signer.Make("acme/web", "octo", now)
		if err := k.Insert(ctx, issued(c), now); err != nil {
			t.Fatalf("key %d: %v", i, err)
		}
	}
	_, c, _ := signer.Make("ACME/web", "octo", now)
	if err := k.Insert(ctx, issued(c), now); !errors.Is(err, agenttoken.ErrRepoFull) {
		t.Fatalf("past MaxPerRepo: %v", err)
	}

	// CI start keys of a removed launcher.
	r := agenttoken.Repo{Name: "acme/app", Host: "github.com", ID: "42"}
	_, ci, _ := signer.MakeCIStart(r, "l-1", "s-ci", agenttoken.RoleBuilder, "", now)
	if err := k.Insert(ctx, issued(ci), now); err != nil {
		t.Fatal(err)
	}
	if got, err := k.CancelParent(ctx, ci.Parent, "launcher removed", now); err != nil || len(got) != 1 || got[0] != ci.Nonce {
		t.Fatalf("CancelParent: %v %v", got, err)
	}
	if got, err := k.CancelParent(ctx, ci.Parent, "again", now); err != nil || len(got) != 0 {
		t.Fatalf("CancelParent again: %v %v", got, err)
	}

	// Loss of admin: the first time stays, zero clears.
	_, oc, _ := signer.MakeOwned("acme/app", "octo", 7, now)
	if err := k.Insert(ctx, issued(oc), now); err != nil {
		t.Fatal(err)
	}
	if at, ok, err := k.SetLostAdmin(ctx, oc.Nonce, now.Add(-time.Hour)); err != nil || !ok || !at.Equal(now.Add(-time.Hour)) {
		t.Fatalf("SetLostAdmin: %v %v %v", at, ok, err)
	}
	if at, _, _ := k.SetLostAdmin(ctx, oc.Nonce, now); !at.Equal(now.Add(-time.Hour)) {
		t.Fatalf("a later loss replaced the first: %v", at)
	}
	if _, ok, err := k.SetLostAdmin(ctx, "nope", now); err != nil || ok {
		t.Fatalf("unknown key: %v %v", ok, err)
	}

	// Changed: everything with a zero since; only what changed after.
	all, clock, err := k.Changed(ctx, time.Time{}, now)
	if err != nil || len(all) != 1+agenttoken.MaxLiveStarts+1+agenttoken.MaxPerRepo+2 || clock.IsZero() {
		t.Fatalf("Changed from zero: %d keys, clock %v, %v", len(all), clock, err)
	}
	if _, ok, err := k.Cancel(ctx, w.Nonce, "admin", 3, now); err != nil || !ok {
		t.Fatal(err)
	}
	got, _, err := k.Changed(ctx, clock, now)
	if err != nil || len(got) != 1 || got[0].Nonce != w.Nonce || got[0].CancelledByID != 3 || len(got[0].Repos) != 1 {
		t.Fatalf("Changed since: %+v %v", got, err)
	}
	if got, err := k.Keys(ctx, []string{w.Nonce, "nope", oc.Nonce}); err != nil || len(got) != 2 {
		t.Fatalf("Keys: %+v %v", got, err)
	}
}

// Filling in a key's repository ID and renaming its repository mark the
// row changed, so the other server copies' next read (Keys.Changed since
// their last one) takes the new ID and name.
func TestKeysChangedByFillAndRename(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	signer, _ := agenttoken.NewSigner(tokenKey)
	k := db.Keys()
	_, c, _ := signer.Make("acme/old", "octo", now)
	_, w, _ := signer.MakeWorker([]string{"acme/old"}, agenttoken.RoleBuilder, "octo", 7, now)
	for _, x := range []agenttoken.Claims{c, w} {
		x.Host, x.RepoID, x.RepoIDs = "", "", nil
		if err := k.Insert(ctx, agenttoken.Issued{Nonce: x.Nonce, Repo: x.Repo, By: x.By, Kind: x.Kind, Role: x.Role, Repos: x.Repos,
			Parent: x.Parent, MakerID: x.ID, Issued: time.Unix(x.Issued, 0).UTC(), Expires: time.Unix(x.Expires, 0).UTC()}, now); err != nil {
			t.Fatal(err)
		}
	}
	_, clock, err := k.Changed(ctx, time.Time{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.FillRepoIDs(ctx, "github.com", codeHost(map[string]string{"acme/old": "42"})); err != nil {
		t.Fatal(err)
	}
	got, clock, err := k.Changed(ctx, clock, now)
	if err != nil || len(got) != 2 {
		t.Fatalf("after the fill: %+v %v, want both keys", got, err)
	}
	for _, g := range got {
		if g.RepoID != "42" && (len(g.RepoIDs) != 1 || g.RepoIDs[0] != "42") {
			t.Fatalf("the fill's ID isn't read: %+v", g)
		}
	}
	if _, err := db.RenameRepo(ctx, "github.com", "42", "acme/new"); err != nil {
		t.Fatal(err)
	}
	got, _, err = k.Changed(ctx, clock, now)
	if err != nil || len(got) != 2 {
		t.Fatalf("after the rename: %+v %v, want both keys", got, err)
	}
	for _, g := range got {
		if g.Repo != "acme/new" && (len(g.Repos) != 1 || g.Repos[0] != "acme/new") {
			t.Fatalf("the new name isn't read: %+v", g)
		}
	}
}

// The server-wide cap (MaxHeld) is checked without counting every key, and
// expired keys don't count.
func TestKeysServerFull(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	signer, _ := agenttoken.NewSigner(tokenKey)
	k := db.Keys()
	fill := func(n int, expires time.Time) {
		t.Helper()
		if _, err := db.pool.Exec(ctx, `INSERT INTO agent_tokens (nonce, repo, made_by, issued, expires, kind)
			SELECT 'fill-' || $3 || '-' || i, 'acme/r' || (i % 1000), 'octo', $1, $2, '' FROM generate_series(1, $4) AS i`,
			now, expires, strconv.FormatInt(expires.Unix(), 10), n); err != nil {
			t.Fatal(err)
		}
	}
	// The organization's cap (#1539) is above the server's here.
	db.SetOrgLimits(orglimits.From(config.OrgLimits{Keys: capOf(config.MaxOrgLimit)}))
	fill(agenttoken.MaxHeld-1, now.Add(time.Hour))
	fill(10, now.Add(-time.Hour))
	_, c, _ := signer.Make("acme/app", "octo", now)
	add := func(c agenttoken.Claims) error {
		return k.Insert(ctx, agenttoken.Issued{Nonce: c.Nonce, Repo: c.Repo, By: c.By, Kind: c.Kind,
			Issued: time.Unix(c.Issued, 0).UTC(), Expires: time.Unix(c.Expires, 0).UTC()}, now)
	}
	if err := add(c); err != nil {
		t.Fatalf("the last key under the cap: %v", err)
	}
	_, c2, _ := signer.Make("acme/app", "octo", now)
	if err := add(c2); !errors.Is(err, agenttoken.ErrServerFull) {
		t.Fatalf("past the cap: %v, want ErrServerFull", err)
	}
}

func TestCodeHostLimits(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 1, 11, 0, 0, 0, time.UTC)
	add := func(repo, id, start, end, resets string, received time.Time) int64 {
		t.Helper()
		r := usage.Report{Repo: repo, ReportID: id, StartID: start, Kind: "final", End: end, ResetsAt: resets, Tokens: usage.Tokens{Read: num(1)}}
		n, _, err := db.AddUsageReport(ctx, r, UsageMeta{ReceivedAt: received})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	add("acme/app", "a", "s-1", usage.EndCodeHostLimit, "2026-11-01T12:30:00Z", at) // until its resets_at
	add("acme/app", "b", "s-2", usage.EndCodeHostLimit, "", at)                     // an hour
	add("acme/app", "c", "s-3", "done", "", at)                                     // another end
	add("acme/app", "d", "", usage.EndCodeHostLimit, "", at)                        // no start
	add("acme/app", "e", "s-4", usage.EndCodeHostLimit, "", at.Add(-2*time.Hour))   // before since
	add("acme/other", "f", "s-5", usage.EndCodeHostLimit, "", at)                   // another repository
	ignored := add("acme/app", "g", "s-6", usage.EndCodeHostLimit, "", at)          // ignored below
	add("acme/app", "h", "s-2", usage.EndCodeHostLimit, "", at.Add(10*time.Minute)) // s-2 again, later
	// s-7: a later report with an earlier reset wins over an older one.
	add("acme/app", "i", "s-7", usage.EndCodeHostLimit, "2026-11-01T18:00:00Z", at)
	add("acme/app", "j", "s-7", usage.EndCodeHostLimit, "2026-11-01T11:45:00Z", at.Add(30*time.Minute))
	// s-8: a later report with a reset replaces an older one without (an hour).
	add("acme/app", "k", "s-8", usage.EndCodeHostLimit, "", at)
	add("acme/app", "l", "s-8", usage.EndCodeHostLimit, "2026-11-01T11:40:00Z", at.Add(30*time.Minute))
	// s-9: a later report without a reset replaces one with a far reset.
	add("acme/app", "m", "s-9", usage.EndCodeHostLimit, "2026-11-01T20:00:00Z", at)
	add("acme/app", "n", "s-9", usage.EndCodeHostLimit, "", at.Add(5*time.Minute))
	// s-10: a later report with another end ends the hold.
	add("acme/app", "o", "s-10", usage.EndCodeHostLimit, "2026-11-01T20:00:00Z", at)
	add("acme/app", "p", "s-10", "done", "", at.Add(5*time.Minute))
	// s-11: a later report without an end (a snapshot) doesn't.
	add("acme/app", "q", "s-11", usage.EndCodeHostLimit, "", at)
	add("acme/app", "r", "s-11", "", "", at.Add(5*time.Minute))
	// s-12: a limit reported again after another end holds again.
	add("acme/app", "s", "s-12", "error", "", at)
	add("acme/app", "t", "s-12", usage.EndCodeHostLimit, "", at.Add(5*time.Minute))
	// s-13: an ignored later end doesn't end the hold.
	add("acme/app", "u", "s-13", usage.EndCodeHostLimit, "", at)
	ignoredEnd := add("acme/app", "v", "s-13", "done", "", at.Add(5*time.Minute))
	for _, id := range []int64{ignored, ignoredEnd} {
		if _, err := db.IgnoreUsageReport(ctx, "acme/app", id, "octo", at, nil); err != nil {
			t.Fatal(err)
		}
	}

	// The stored resets_at comes back.
	got, err := db.StartReports(ctx, "acme/app", "s-1")
	if err != nil || len(got) != 1 || got[0].ResetsAt != "2026-11-01T12:30:00Z" {
		t.Fatalf("StartReports: %+v, %v", got, err)
	}
	// The limit reports have an index of their own, so each dispatcher run
	// doesn't read every report of the day (#1405).
	var def string
	if err := db.pool.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'usage_reports_code_host_limit'`).Scan(&def); err != nil {
		t.Fatalf("the code_host_limit index is missing: %v", err)
	}
	if !strings.Contains(def, "code_host_limit") || !strings.Contains(def, "ignored_at IS NULL") {
		t.Fatalf("index: %s", def)
	}
	// CodeHostLimits and CodeHostLimitedKeys spell the end as a literal so
	// a generic plan can use that index (#1440): it must stay the same word.
	if usage.EndCodeHostLimit != "code_host_limit" {
		t.Fatalf("usage.EndCodeHostLimit = %q: update the literal in CodeHostLimits and CodeHostLimitedKeys", usage.EndCodeHostLimit)
	}
	limits, err := db.CodeHostLimits(ctx, "Acme/App", at.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]time.Time{
		"s-1":  time.Date(2026, 11, 1, 12, 30, 0, 0, time.UTC),
		"s-2":  at.Add(10*time.Minute + usage.CodeHostWait),
		"s-7":  time.Date(2026, 11, 1, 11, 45, 0, 0, time.UTC),
		"s-8":  time.Date(2026, 11, 1, 11, 40, 0, 0, time.UTC),
		"s-9":  at.Add(5*time.Minute + usage.CodeHostWait),
		"s-11": at.Add(usage.CodeHostWait),
		"s-12": at.Add(5*time.Minute + usage.CodeHostWait),
		"s-13": at.Add(usage.CodeHostWait),
	}
	if len(limits) != len(want) {
		t.Fatalf("CodeHostLimits = %v, want %v", limits, want)
	}
	for start, until := range want {
		if !limits[start].Equal(until) {
			t.Errorf("%s waits until %v, want %v", start, limits[start], until)
		}
	}
}

// #573: a code_host_limit report holds the worker key that confirmed the
// start, in any repository; a key waits until the latest end across its
// limited starts, even when an older report ends later; starts
// nobody confirmed, other ends and ignored reports hold no key.
func TestCodeHostLimitedKeys(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 1, 11, 0, 0, 0, time.UTC)
	sent := func(repo, id, key string) {
		t.Helper()
		if err := db.AddStart(ctx, launcher.Start{ID: id, Repo: repo, LauncherID: "w-1", Role: "builder", Reason: "free task", At: at, Result: launcher.ResultPending}); err != nil {
			t.Fatal(err)
		}
		if key == "" {
			return
		}
		db.OfferStart(ctx, repo, id, "standard", at)
		db.AnswerStart(ctx, repo, id, key, at)
		if _, ok, err := db.AckStart(ctx, id, key, "", "", at); !ok || err != nil {
			t.Fatalf("ack %s: %v %v", id, ok, err)
		}
	}
	report := func(repo, id, start, end, resets string, received time.Time) int64 {
		t.Helper()
		r := usage.Report{Repo: repo, ReportID: id, StartID: start, Kind: "final", End: end, ResetsAt: resets, Tokens: usage.Tokens{Read: num(1)}}
		n, _, err := db.AddUsageReport(ctx, r, UsageMeta{ReceivedAt: received})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	sent("acme/app", "s-1", "key1")
	report("acme/app", "a", "s-1", usage.EndCodeHostLimit, "2026-11-01T12:30:00Z", at)
	// key2: two limited starts in two repositories; the older report's
	// reset (18:00) ends later than the newer one's default wait, so it holds.
	sent("acme/app", "s-2", "key2")
	sent("Acme/Other", "s-3", "key2")
	report("acme/app", "b", "s-2", usage.EndCodeHostLimit, "2026-11-01T18:00:00Z", at)
	report("acme/other", "c", "s-3", usage.EndCodeHostLimit, "", at.Add(10*time.Minute))
	// key3: its run went on and ended otherwise.
	sent("acme/app", "s-4", "key3")
	report("acme/app", "d", "s-4", usage.EndCodeHostLimit, "", at)
	report("acme/app", "e", "s-4", "done", "", at.Add(time.Minute))
	// No worker confirmed s-5 (another kind of launcher): no key.
	sent("acme/app", "s-5", "")
	report("acme/app", "f", "s-5", usage.EndCodeHostLimit, "", at)
	// key4: ignored report; key5: before since.
	sent("acme/app", "s-6", "key4")
	ignored := report("acme/app", "g", "s-6", usage.EndCodeHostLimit, "", at)
	if _, err := db.IgnoreUsageReport(ctx, "acme/app", ignored, "octo", at, nil); err != nil {
		t.Fatal(err)
	}
	sent("acme/app", "s-7", "key5")
	report("acme/app", "h", "s-7", usage.EndCodeHostLimit, "", at.Add(-2*time.Hour))
	// The same start ID in another repository, confirmed by key6, is
	// another start: s-1's report doesn't hold key6.
	sent("acme/third", "s-1", "key6")

	keys, err := db.CodeHostLimitedKeys(ctx, at.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]time.Time{
		"key1": time.Date(2026, 11, 1, 12, 30, 0, 0, time.UTC),
		"key2": time.Date(2026, 11, 1, 18, 0, 0, 0, time.UTC),
	}
	if len(keys) != len(want) {
		t.Fatalf("CodeHostLimitedKeys = %v, want %v", keys, want)
	}
	for k, until := range want {
		if !keys[k].Equal(until) {
			t.Errorf("%s waits until %v, want %v", k, keys[k], until)
		}
	}
}

// #573: the worker keys whose sent starts called in as one of the given
// accounts (any case), across repositories; starts with no account, not
// confirmed by a worker, or before since are left out.
func TestKeysCalledInAs(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 1, 11, 0, 0, 0, time.UTC)
	start := func(repo, id, key, login string, when time.Time) {
		t.Helper()
		if err := db.AddStart(ctx, launcher.Start{ID: id, Repo: repo, LauncherID: "w-1", Role: "builder", Reason: "free task", At: when, Result: launcher.ResultPending}); err != nil {
			t.Fatal(err)
		}
		if key != "" {
			db.OfferStart(ctx, repo, id, "standard", when)
			db.AnswerStart(ctx, repo, id, key, when)
			if _, ok, err := db.AckStart(ctx, id, key, "", "", when); !ok || err != nil {
				t.Fatalf("ack %s: %v %v", id, ok, err)
			}
		}
		if login != "" {
			if ok, err := db.MarkCalledInBy(ctx, repo, id, when.Add(time.Minute), login, 7); !ok || err != nil {
				t.Fatalf("call-in %s: %v %v", id, ok, err)
			}
		}
	}
	start("acme/app", "s-1", "key1", "Busy-Bot", at)
	start("Acme/Other", "s-2", "key1", "busy-bot", at)
	start("acme/app", "s-3", "key2", "alice", at)
	start("acme/app", "s-4", "key3", "", at)     // called in through the API
	start("acme/app", "s-5", "", "busy-bot", at) // another kind of launcher
	start("acme/app", "s-6", "key4", "busy-bot", at.Add(-48*time.Hour))
	start("acme/app", "s-7", "key5", "Alice", at)

	got, err := db.KeysCalledInAs(ctx, []string{"BUSY-BOT", "alice", ""}, at.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || strings.Join(got["key1"], ",") != "busy-bot" || strings.Join(got["key2"], ",") != "alice" || strings.Join(got["key5"], ",") != "alice" {
		t.Fatalf("KeysCalledInAs = %v", got)
	}
	if got, err := db.KeysCalledInAs(ctx, nil, at.Add(-24*time.Hour)); err != nil || len(got) != 0 {
		t.Fatalf("no logins: %v %v", got, err)
	}
}
