package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agents"
	"github.com/mergepace/mergepace/internal/launcher"
)

// The first call adds a name (any case of the repository), later ones move
// its last call; accepting marks it once; the list is bounded, names not
// accepted dropped first.
func TestAgentsSeen(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 1, 1, 12, 0, 0, time.UTC)
	first, err := db.NoteAgent(ctx, "Acme/App", agents.Sighting{Name: "builder-c", Login: "octo", Connector: true}.Agent(t0))
	if err != nil || !first {
		t.Fatalf("first call: %v %v", first, err)
	}
	first, err = db.NoteAgent(ctx, "acme/app", agents.Sighting{Name: "builder-c-s-7f3c", Login: "octo", StartKnown: func(string) bool { return true }}.Agent(t0.Add(time.Hour)))
	if err != nil || first {
		t.Fatalf("second call: %v %v", first, err)
	}
	// An older call (from another copy) doesn't move it back.
	db.NoteAgent(ctx, "acme/app", agents.Sighting{Name: "builder-c", Login: "old", Connector: true}.Agent(t0.Add(time.Minute)))
	a, ok, err := db.AgentSeen(ctx, "ACME/app", "builder-c")
	if err != nil || !ok || !a.FirstSeen.Equal(t0) || !a.LastSeen.Equal(t0.Add(time.Hour)) || a.Via != agents.ViaStart || a.Login != "octo" || a.Accepted() {
		t.Fatalf("got %+v %v %v", a, ok, err)
	}
	if n, err := db.AcceptAgents(ctx, "acme/app", "builder-c", "admin", t0); err != nil || n != 1 {
		t.Fatalf("accept: %d %v", n, err)
	}
	if n, _ := db.AcceptAgents(ctx, "acme/app", "", "other", t0.Add(time.Hour)); n != 0 {
		t.Fatal("accepted twice")
	}
	a, _, _ = db.AgentSeen(ctx, "acme/app", "builder-c")
	if a.AcceptedBy != "admin" || !a.AcceptedAt.Equal(t0) {
		t.Fatalf("accepted: %+v", a)
	}
	for i := range agents.MaxPerRepo + 3 {
		if _, err := db.NoteAgent(ctx, "acme/app", agents.Sighting{Name: fmt.Sprintf("b%03d", i)}.Agent(t0.Add(2*time.Hour+time.Duration(i)*time.Minute))); err != nil {
			t.Fatal(err)
		}
	}
	// Kept: the accepted builder-c and the 199 newest b names.
	list, err := db.AgentsSeen(ctx, "acme/app")
	if err != nil || len(list) != agents.MaxPerRepo || list[0].Name != fmt.Sprintf("b%03d", agents.MaxPerRepo+2) {
		t.Fatalf("list: %d %v", len(list), err)
	}
	if a, ok, _ := db.AgentSeen(ctx, "acme/app", "builder-c"); !ok || !a.Accepted() {
		t.Error("the accepted name was dropped while names not accepted were kept")
	}
	if _, ok, _ := db.AgentSeen(ctx, "acme/app", "b003"); ok {
		t.Error("the oldest name not accepted was kept")
	}
	if _, ok, _ := db.AgentSeen(ctx, "acme/app", "b004"); !ok {
		t.Error("a newer name not accepted was dropped")
	}
	if list, _ := db.AgentsSeen(ctx, "other/repo"); len(list) != 0 {
		t.Error("another repository's names")
	}
}

// #275: a call with a key keeps the key's ID; a newer call without one keeps
// it, a newer one with another key replaces it, an older one changes
// nothing.
func TestAgentsSeenKeyID(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 1, 1, 12, 0, 0, time.UTC)
	key := func() string {
		t.Helper()
		a, ok, err := db.AgentSeen(ctx, "acme/app", "b1")
		if err != nil || !ok {
			t.Fatalf("read: %v %v", ok, err)
		}
		return a.KeyID
	}
	db.NoteAgent(ctx, "acme/app", agents.Sighting{Name: "b1"}.Agent(t0))
	if k := key(); k != "" {
		t.Fatalf("no key yet: %q", k)
	}
	db.NoteAgent(ctx, "acme/app", agents.Sighting{Name: "b1", KeyID: "k1"}.Agent(t0.Add(time.Minute)))
	db.NoteAgent(ctx, "acme/app", agents.Sighting{Name: "b1", Connector: true}.Agent(t0.Add(2*time.Minute)))
	if k := key(); k != "k1" {
		t.Fatalf("a call without a key: %q", k)
	}
	db.NoteAgent(ctx, "acme/app", agents.Sighting{Name: "b1", KeyID: "k2"}.Agent(t0.Add(3*time.Minute)))
	db.NoteAgent(ctx, "acme/app", agents.Sighting{Name: "b1", KeyID: "k0"}.Agent(t0))
	if k := key(); k != "k2" {
		t.Fatalf("after another key and an older call: %q", k)
	}
	if list, err := db.AgentsSeen(ctx, "acme/app"); err != nil || len(list) != 1 || list[0].KeyID != "k2" {
		t.Fatalf("list: %+v %v", list, err)
	}
}

// The launcher an agent last came from is the one that made its start: a
// start or a name the database doesn't know changes nothing (ok false), the
// same launcher again is already recorded (ok true), and a newer start
// moves it.
func TestAgentLaunchers(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 1, 1, 12, 0, 0, time.UTC)
	for i, id := range []string{"l-aaaaaaaaaaaa", "l-bbbbbbbbbbbb"} {
		s := launcher.Start{ID: fmt.Sprintf("s-000000000%d", i+1), Repo: "Acme/App", LauncherID: id, Role: launcher.RoleBuilder, Rule: "new_work", At: t0, Result: launcher.ResultPending}
		if err := db.AddStart(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.NoteAgent(ctx, "acme/app", agents.Sighting{Name: "octo/builder-s-0000000001"}.Agent(t0)); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.NoteAgentLauncher(ctx, "acme/app", "octo/builder", "s-00000000ff"); err != nil || ok {
		t.Fatalf("unknown start: %v %v", ok, err)
	}
	if ok, err := db.NoteAgentLauncher(ctx, "acme/app", "octo/other", "s-0000000001"); err != nil || ok {
		t.Fatalf("unknown name: %v %v", ok, err)
	}
	if ok, err := db.NoteAgentLauncher(ctx, "ACME/app", "octo/builder", "s-0000000001"); err != nil || !ok {
		t.Fatalf("first: %v %v", ok, err)
	}
	if ok, err := db.NoteAgentLauncher(ctx, "acme/app", "octo/builder", "s-0000000001"); err != nil || !ok {
		t.Fatalf("already recorded: %v %v", ok, err)
	}
	got, err := db.AgentLaunchers(ctx, "Acme/App")
	if err != nil || len(got) != 1 || got["octo/builder"] != "l-aaaaaaaaaaaa" {
		t.Fatalf("got %v %v", got, err)
	}
	db.NoteAgentLauncher(ctx, "acme/app", "octo/builder", "s-0000000002")
	if got, _ := db.AgentLaunchers(ctx, "acme/app"); got["octo/builder"] != "l-bbbbbbbbbbbb" {
		t.Fatalf("newer start: %v", got)
	}
	if got, _ := db.AgentLaunchers(ctx, "acme/other"); len(got) != 0 {
		t.Fatalf("another repository: %v", got)
	}
}

// #1966: an agent seen keeps the start ID it last called in with, so the
// Agents page matches its run exactly: a start or a name the database
// doesn't know changes nothing, a newer start replaces it, another
// repository's agents aren't read, and at most agents.MaxPerRepo come back,
// the agents seen latest.
func TestAgentStarts(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	for i, id := range []string{"s-0000000001", "s-0000000002"} {
		s := launcher.Start{ID: id, Repo: "Acme/App", LauncherID: fmt.Sprintf("l-%012d", i), Role: launcher.RoleReviewer, Rule: "review", At: t0, Result: launcher.ResultPending}
		if err := db.AddStart(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.NoteAgent(ctx, "acme/app", agents.Sighting{Name: "octo/reviewer-a"}.Agent(t0)); err != nil {
		t.Fatal(err)
	}
	if got, err := db.AgentStarts(ctx, "acme/app"); err != nil || len(got) != 0 {
		t.Fatalf("before any start: %v %v", got, err)
	}
	db.NoteAgentLauncher(ctx, "acme/app", "octo/reviewer-a", "s-00000000ff")
	db.NoteAgentLauncher(ctx, "acme/app", "octo/other", "s-0000000001")
	if got, _ := db.AgentStarts(ctx, "acme/app"); len(got) != 0 {
		t.Fatalf("an unknown start or name saved %v", got)
	}
	if ok, err := db.NoteAgentLauncher(ctx, "ACME/app", "octo/reviewer-a", "s-0000000001"); err != nil || !ok {
		t.Fatalf("first: %v %v", ok, err)
	}
	if got, err := db.AgentStarts(ctx, "Acme/App"); err != nil || len(got) != 1 || got["octo/reviewer-a"] != "s-0000000001" {
		t.Fatalf("got %v %v", got, err)
	}
	db.NoteAgentLauncher(ctx, "acme/app", "octo/reviewer-a", "s-00000000ff")
	if got, _ := db.AgentStarts(ctx, "acme/app"); got["octo/reviewer-a"] != "s-0000000001" {
		t.Fatalf("an unknown start replaced it: %v", got)
	}
	db.NoteAgentLauncher(ctx, "acme/app", "octo/reviewer-a", "s-0000000002")
	if got, _ := db.AgentStarts(ctx, "acme/app"); got["octo/reviewer-a"] != "s-0000000002" {
		t.Fatalf("newer start: %v", got)
	}
	if got, _ := db.AgentStarts(ctx, "acme/other"); len(got) != 0 {
		t.Fatalf("another repository: %v", got)
	}

	// More rows than the cap (written directly: NoteAgent keeps the list
	// bounded itself): the latest agents.MaxPerRepo come back.
	if _, err := db.pool.Exec(ctx, `INSERT INTO agents_seen (repo, name, via, first_seen, last_seen, start_id)
		SELECT 'acme/many', 'octo/r-' || i, 'start', $1::timestamptz, $1::timestamptz + i * interval '1 second', 's-' || lpad(i::text, 10, '0')
		FROM generate_series(1, $2::int) i`, t0, agents.MaxPerRepo+1); err != nil {
		t.Fatal(err)
	}
	got, err := db.AgentStarts(ctx, "acme/many")
	if err != nil || len(got) != agents.MaxPerRepo {
		t.Fatalf("got %d starts, %v; want %d", len(got), err, agents.MaxPerRepo)
	}
	if _, ok := got["octo/r-1"]; ok {
		t.Errorf("the agent seen longest ago came back past the cap")
	}
}

// #1585: the task size a key last waited with is kept on each agent seen
// using that key, read back after a restart (a new read of the rows): a
// key no agent uses changes nothing, a newer wait moves it, and another
// repository's agents on the same key are not touched.
func TestAgentTiers(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 12, 18, 0, 0, 0, time.UTC)
	for _, a := range []struct{ repo, name, key string }{
		{"acme/app", "octo/builder", "k-1"},
		{"acme/app", "octo/reviewer", "k-2"},
		{"acme/app", "octo/solo", ""},
		{"acme/other", "octo/builder", "k-1"},
	} {
		if _, err := db.NoteAgent(ctx, a.repo, agents.Agent{Name: a.name, Via: agents.ViaKey, KeyID: a.key, FirstSeen: t0, LastSeen: t0}); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := db.AgentTiers(ctx, "acme/app"); err != nil || len(got) != 0 {
		t.Fatalf("before any wait: %v %v", got, err)
	}
	for _, k := range []struct {
		key, tier string
		found     int
	}{{"k-9", "light", 0}, {"", "strong", 0}, {"k-1", "", 0}, {"k-1", "light", 1}, {"k-1", "strong", 1}, {"k-1", "strong", 1}} {
		if found, err := db.NoteKeyTier(ctx, []string{"Acme/App", "acme/none"}, k.key, k.tier); err != nil || found != k.found {
			t.Fatalf("%+v: found %d, err %v", k, found, err)
		}
	}
	got, err := db.AgentTiers(ctx, "ACME/app")
	if err != nil || len(got) != 1 || got["octo/builder"] != "strong" {
		t.Fatalf("got %v %v, want octo/builder strong", got, err)
	}
	if got, _ := db.AgentTiers(ctx, "acme/other"); len(got) != 0 {
		t.Fatalf("another repository: %v", got)
	}
	// A call with the same key, or without one, keeps it; a newer call with
	// another key forgets the old key's tier.
	for i, key := range []string{"k-1", ""} {
		if _, err := db.NoteAgent(ctx, "acme/app", agents.Agent{Name: "octo/builder", Via: agents.ViaKey, KeyID: key, FirstSeen: t0, LastSeen: t0.Add(time.Duration(i+1) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := db.AgentTiers(ctx, "acme/app"); got["octo/builder"] != "strong" {
		t.Fatalf("same key: %v, want strong kept", got)
	}
	if _, err := db.NoteAgent(ctx, "acme/app", agents.Agent{Name: "octo/builder", Via: agents.ViaKey, KeyID: "k-3", FirstSeen: t0, LastSeen: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.AgentTiers(ctx, "acme/app"); len(got) != 0 {
		t.Fatalf("another key: %v, want the old key's tier forgotten", got)
	}
}

// #1619: a tier counts only for the key it was saved for. An older copy
// changes an agent's key without touching its tier: the old key's tier
// isn't shown, and the next call with the new key (or a wait saved for
// it) shows the new key's. A new agent on a key with a saved tier starts
// with it, and one waiting on two repositories is saved in both at once.
func TestAgentTiersFollowKey(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 12, 18, 0, 0, 0, time.UTC)
	note := func(repo, name, key string, at time.Time) {
		t.Helper()
		if _, err := db.NoteAgent(ctx, repo, agents.Agent{Name: name, Via: agents.ViaKey, KeyID: key, FirstSeen: t0, LastSeen: at}); err != nil {
			t.Fatal(err)
		}
	}
	tiers := func() map[string]string {
		t.Helper()
		got, err := db.AgentTiers(ctx, "acme/app")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	note("acme/app", "octo/a", "k-old", t0)
	note("acme/app", "octo/b", "k-new", t0)
	note("acme/other", "octo/c", "k-new", t0)
	if found, err := db.NoteKeyTier(ctx, []string{"acme/app"}, "k-old", "strong"); err != nil || found != 1 {
		t.Fatalf("found %d, err %v", found, err)
	}
	if found, err := db.NoteKeyTier(ctx, []string{"acme/app", "acme/other"}, "k-new", "light"); err != nil || found != 2 {
		t.Fatalf("found %d, err %v", found, err)
	}
	if got := tiers(); got["octo/a"] != "strong" || got["octo/b"] != "light" {
		t.Fatalf("saved: %v", got)
	}
	if got, _ := db.AgentTiers(ctx, "acme/other"); got["octo/c"] != "light" {
		t.Fatalf("second repository: %v", got)
	}
	// An older copy moves octo/a to k-new, leaving its tier as it was.
	if _, err := db.pool.Exec(ctx, `UPDATE agents_seen SET key_id = 'k-new', last_seen = $1 WHERE repo = 'acme/app' AND name = 'octo/a'`, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := tiers(); got["octo/a"] != "" {
		t.Fatalf("after an older copy's key change: %v, want the old key's tier hidden", got)
	}
	note("acme/app", "octo/a", "k-new", t0.Add(2*time.Minute))
	if got := tiers(); got["octo/a"] != "light" {
		t.Fatalf("next call with the new key: %v, want light", got)
	}
	// A newer call with another key takes that key's tier, and a new agent
	// on a key starts with its tier.
	note("acme/app", "octo/a", "k-old", t0.Add(3*time.Minute))
	note("acme/app", "octo/d", "k-new", t0.Add(3*time.Minute))
	if got := tiers(); got["octo/a"] != "" || got["octo/d"] != "light" {
		t.Fatalf("key change and new agent: %v", got)
	}
}

// #2966: forgetting removes one name in one repository.
func TestForgetAgent(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 1, 1, 12, 0, 0, time.UTC)
	for _, repo := range []string{"acme/app", "other/repo"} {
		for _, n := range []string{"a", "b"} {
			if _, err := db.NoteAgent(ctx, repo, agents.Sighting{Name: n}.Agent(t0)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if found, err := db.ForgetAgent(ctx, "Acme/App", "a"); err != nil || !found {
		t.Fatalf("forget: %v %v", found, err)
	}
	if found, _ := db.ForgetAgent(ctx, "acme/app", "a"); found {
		t.Error("forgot a name twice")
	}
	if _, ok, _ := db.AgentSeen(ctx, "acme/app", "a"); ok {
		t.Error("still kept")
	}
	for _, kept := range [][2]string{{"acme/app", "b"}, {"other/repo", "a"}} {
		if _, ok, _ := db.AgentSeen(ctx, kept[0], kept[1]); !ok {
			t.Errorf("%v was forgotten too", kept)
		}
	}
	if first, err := db.NoteAgent(ctx, "acme/app", agents.Sighting{Name: "a"}.Agent(t0)); err != nil || !first {
		t.Fatalf("calling in again: first %v, %v", first, err)
	}
}
