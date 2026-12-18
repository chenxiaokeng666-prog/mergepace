package lease

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestStoreLifecycleAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	l, err := s.Grant("acme/app", "builder-1", "#12", []string{"api/**"}, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Grant("other/repo", "builder-1", "#1", nil, time.Hour, now); err != nil {
		t.Fatal(err)
	}
	if got := s.Active("acme/app", now); len(got) != 1 || got[0].ID != l.ID {
		t.Fatalf("active = %+v", got)
	}

	// Reopen from disk.
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.Find("acme/app", "builder-1", "#12", now); !ok {
		t.Fatal("lease lost after reopening")
	}

	// Expiry and renewal.
	if got := s2.Active("acme/app", now.Add(2*time.Hour)); len(got) != 0 {
		t.Fatalf("expired lease still active: %+v", got)
	}
	if _, err := s2.Renew(l.ID, time.Hour, now.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := s2.Active("acme/app", now.Add(80*time.Minute)); len(got) != 1 {
		t.Fatalf("renewed lease should still be active: %+v", got)
	}
	if err := s2.Release(l.ID); err != nil {
		t.Fatal(err)
	}
	if err := s2.Release(l.ID); err != ErrNotFound {
		t.Fatalf("second release: got %v, want ErrNotFound", err)
	}
}

func TestOwner(t *testing.T) {
	cases := []struct {
		a, b  string
		owner string
		same  bool
	}{
		{"octo/builder-1", "octo/builder-2", "octo", true},
		{"octo/builder-1", "Octo/builder-2", "octo", true}, // logins ignore case
		{"octo/builder-1", "rival/builder-1", "octo", false},
		{"builder-1", "builder-2", "", false}, // no owner: never the same
		{"builder-1", "builder-1", "", false},
		// ASCII case only: the Kelvin sign (U+212A) isn't "k".
		{"\u212aate/b1", "kate/b1", "\u212aate", false},
		{"kate/b1", "\u212aate/b1", "kate", false},
		{"octo/b1", "octo1/b1", "octo", false},
	}
	for _, c := range cases {
		if got := Owner(c.a); got != c.owner {
			t.Errorf("Owner(%q) = %q, want %q", c.a, got, c.owner)
		}
		if got := SameOwner(c.a, c.b); got != c.same {
			t.Errorf("SameOwner(%q, %q) = %v, want %v", c.a, c.b, got, c.same)
		}
	}
}

func TestLastNews(t *testing.T) {
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	granted := Lease{Granted: now, Expires: now.Add(2 * time.Hour)}
	if got := granted.LastNews(); !got.Equal(now) {
		t.Fatalf("never renewed: %v, want the grant", got)
	}
	// The expiry tells nothing: only news counts.
	later := Lease{Granted: now, Expires: now.Add(50*time.Minute + 2*time.Hour)}
	if got := later.LastNews(); !got.Equal(now) {
		t.Fatalf("expiry: %v, want the grant", got)
	}
	// The latest of the grant, the renewal and LastSeen wins.
	renewed := Lease{Granted: now, Renewed: now.Add(time.Hour), LastSeen: now.Add(30 * time.Minute)}
	if got := renewed.LastNews(); !got.Equal(now.Add(time.Hour)) {
		t.Fatalf("%v, want the renewal", got)
	}
	renewed.LastSeen = now.Add(90 * time.Minute)
	if got := renewed.LastNews(); !got.Equal(now.Add(90 * time.Minute)) {
		t.Fatalf("%v, want LastSeen", got)
	}
}

func TestLeaseJSON(t *testing.T) {
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	b, err := json.Marshal(Lease{ID: "a", Granted: now, Expires: now.Add(time.Hour), From: "octo/builder-a", FromQuiet: 20 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); strings.Contains(s, "renewed") || strings.Contains(s, "quiet") || !strings.Contains(s, `"from":"octo/builder-a"`) {
		t.Fatalf("json = %s, want no renewed (never renewed), no from_quiet, and from", s)
	}
	b, _ = json.Marshal(Lease{ID: "a", Renewed: now})
	if !strings.Contains(string(b), `"renewed":"2026-10-31T12:00:00Z"`) {
		t.Fatalf("json = %s, want renewed", b)
	}
}

// Who claimed a lease is kept in the lease file but never sent, and leases
// another known holder made under the same name aren't found as yours.
func TestHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	a, _ := s.GrantBy("acme/app", "b1", "token:A", "#1", []string{"a.go"}, time.Hour, now)
	old, _ := s.Grant("acme/app", "b2", "#2", nil, time.Hour, now)
	if a.Holder != "token:A" || old.Holder != "" {
		t.Fatalf("holders %q %q", a.Holder, old.Holder)
	}
	if b, _ := json.Marshal(a); strings.Contains(string(b), "token:A") {
		t.Fatalf("the holder is sent: %s", b)
	}
	if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), `"holder": "token:A"`) {
		t.Fatalf("the holder isn't in the lease file: %s", raw)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s2.Get(a.ID, now); got.Holder != "token:A" {
		t.Fatalf("after reopening: holder %q", got.Holder)
	}
	if got, _ := s2.Get(old.ID, now); got.Holder != "" {
		t.Fatalf("after reopening: old lease holder %q", got.Holder)
	}

	for _, c := range []struct {
		agent, holder string
		want          bool
	}{
		{"b1", "token:A", true},
		{"b1", "", true}, // a caller naming no holder (today's rules)
		{"b1", "token:B", false},
		{"b2", "token:B", true}, // a lease with no holder
	} {
		task := map[string]string{"b1": "#1", "b2": "#2"}[c.agent]
		if _, ok := s2.FindHeld("acme/app", c.agent, task, c.holder, now); ok != c.want {
			t.Errorf("FindHeld(%s, %q) = %v, want %v", c.agent, c.holder, ok, c.want)
		}
	}

	// A takeover records the new holder.
	tk, err := s2.TakeOverBy(nil, "acme/app", "octo/b3", "account:7", "#3", nil, time.Hour, 0, now)
	if err != nil || tk.Holder != "account:7" {
		t.Fatalf("takeover: %+v %v", tk, err)
	}
}

// Start IDs (#68): a later run of the same role ("octo/builder-a-s-2222")
// takes over an earlier run's quiet claim ("octo/builder-a-s-1111"), since
// takeover goes by owner. Finding a held claim stays by full name, so two
// runs of one role at once are two agents.
func TestStartIDsAcrossRuns(t *testing.T) {
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	s, _ := Open("")
	old, _ := s.Grant("acme/app", "octo/builder-a-s-1111", "#36", []string{"api/**"}, time.Hour, now)
	if _, ok := s.Find("acme/app", "octo/builder-a-s-2222", "#36", now); ok {
		t.Fatal("another run's claim was found as this run's own")
	}
	if _, err := s.TakeOver([]string{old.ID}, "acme/app", "octo/builder-a-s-2222", "#36", []string{"api/**"}, time.Hour, 15*time.Minute, now.Add(5*time.Minute)); err == nil {
		t.Fatal("took over a run that is still working")
	}
	l, err := s.TakeOver([]string{old.ID}, "acme/app", "octo/builder-a-s-2222", "#36", []string{"api/**"}, time.Hour, 15*time.Minute, now.Add(20*time.Minute))
	if err != nil || l.From != "octo/builder-a-s-1111" {
		t.Fatalf("takeover by a later run: %+v %v", l, err)
	}
	if _, ok := s.Find("acme/app", "octo/builder-a-s-2222", "#36", now.Add(20*time.Minute)); !ok {
		t.Fatal("the later run doesn't hold the claim it took over")
	}
}

// #390: a claim a person made in their own name is theirs by account ID. A
// renamed login keeps it; whoever takes over an old login doesn't get it.
// A claim made through a key isn't the person's; one made before holders
// were kept compares the login in front of its agent name.
func TestHeldByPerson(t *testing.T) {
	held := Lease{Agent: "octo/b1", Holder: AccountHolder(1)}
	for _, c := range []struct {
		name  string
		l     Lease
		id    int64
		login string
		want  bool
	}{
		{"the person", held, 1, "octo", true},
		{"the person, renamed", held, 1, "octocat", true},
		{"someone who took over the login", held, 2, "octo", false},
		{"no account ID", held, 0, "octo", false},
		{"a key's claim under the same login", Lease{Agent: "octo/b1", Holder: "token:abc"}, 1, "octo", false},
		{"the shared token's claim", Lease{Agent: "octo/b1", Holder: "shared"}, 1, "octo", false},
		{"old claim, the same login", Lease{Agent: "OCTO/b1"}, 2, "octo", true},
		{"old claim, another login", Lease{Agent: "octo/b1"}, 1, "octocat", false},
	} {
		if got := c.l.HeldByPerson(c.id, c.login); got != c.want {
			t.Errorf("%s: HeldByPerson = %v, want %v", c.name, got, c.want)
		}
	}
}

// Any call from the claim's agent is news: it moves LastSeen and the claim
// lasts the claim length from then. A claim with no news ends.
func TestSeenKeepsAClaim(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	s, _ := Open("")
	var kinds []string
	s.OnEvent = func(kind string, l Lease) { kinds = append(kinds, kind+" "+l.Agent) }
	ttl := time.Hour
	busy, _ := s.GrantBy("acme/app", "octo/b1", "token:a", "#1", []string{"a/**"}, ttl, now)
	quiet, _ := s.GrantBy("acme/app", "octo/b2", "token:b", "#2", []string{"b/**"}, ttl, now)
	if !busy.LastSeen.Equal(now) {
		t.Fatalf("a grant is news: LastSeen %v", busy.LastSeen)
	}

	// b1 calls every 40 minutes (never renewing); b2 says nothing.
	for i := 1; i <= 3; i++ {
		at := now.Add(time.Duration(i) * 40 * time.Minute)
		n, err := s.Seen("ACME/app", "octo/b1", "token:a", ttl, at)
		if err != nil || n != 1 {
			t.Fatalf("call %d: changed %d, err %v; want 1", i, n, err)
		}
		s.Expire(at)
	}
	end := now.Add(120 * time.Minute)
	l, ok := s.Get(busy.ID, end)
	if !ok || !l.LastSeen.Equal(end) || !l.Expires.Equal(end.Add(ttl)) || !l.Renewed.IsZero() {
		t.Fatalf("busy claim = %+v (ok %v), want seen at %v and lasting until %v", l, ok, end, end.Add(ttl))
	}
	if _, ok := s.Get(quiet.ID, end); ok {
		t.Fatal("a claim with no news for the claim length is still active")
	}
	if len(kinds) != 3 || kinds[2] != "expired octo/b2" {
		t.Fatalf("events %q, want the quiet claim expired", kinds)
	}
}

// Only the claim's own agent (full name) and holder count, and calls close
// together save nothing.
func TestSeenOnlyItsOwnAgent(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	s, _ := Open("")
	ttl := time.Hour
	l, _ := s.GrantBy("acme/app", "builder-a-s-1111", "shared", "#1", []string{"a/**"}, ttl, now)
	at := now.Add(30 * time.Minute)
	for _, c := range []struct{ repo, agent, holder string }{
		{"acme/other", "builder-a-s-1111", "shared"},
		{"acme/app", "builder-a-s-2222", "shared"},
		{"acme/app", "builder-a-s-1111", "token:x"},
		{"acme/app", "builder-a-s-1111", ""},
	} {
		if n, _ := s.Seen(c.repo, c.agent, c.holder, ttl, at); n != 0 {
			t.Fatalf("%+v changed %d claims, want none", c, n)
		}
	}
	v := s.Version()
	if n, _ := s.Seen("acme/app", "builder-a-s-1111", "shared", ttl, now.Add(30*time.Second)); n != 0 || s.Version() != v {
		t.Fatal("a call less than a minute after the last news saved the claim")
	}
	if got, _ := s.Get(l.ID, at); !got.LastSeen.Equal(now) {
		t.Fatalf("LastSeen %v, want unchanged", got.LastSeen)
	}
}

// Seen ignores the agent name's case, but not its start ID (#958).
func TestSeenIgnoresNameCase(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	s, _ := Open("")
	ttl := time.Hour
	l, _ := s.GrantBy("acme/app", "Octo/Builder-A-s-1111", "shared", "#1", []string{"a/**"}, ttl, now)
	at := now.Add(30 * time.Minute)
	if n, err := s.Seen("acme/app", " octo/BUILDER-a-s-1111 ", "shared", ttl, at); n != 1 || err != nil {
		t.Fatalf("news in another case changed %d claims (%v), want 1", n, err)
	}
	if got, _ := s.Get(l.ID, at); !got.LastSeen.Equal(at) || !got.Expires.Equal(at.Add(ttl)) {
		t.Fatalf("after news in another case: %+v, want seen at %v", got, at)
	}
	if n, _ := s.Seen("acme/app", "octo/builder-a-s-2222", "shared", ttl, at.Add(10*time.Minute)); n != 0 {
		t.Fatalf("another run (start ID) changed %d claims, want none", n)
	}
}

// A restart keeps LastSeen: the lease file saves it.
func TestSeenSurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases.json")
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	l, _ := s.GrantBy("acme/app", "octo/b1", "token:a", "#1", nil, time.Hour, now)
	seen := now.Add(20 * time.Minute)
	if _, err := s.Seen("acme/app", "octo/b1", "token:a", time.Hour, seen); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := s2.Get(l.ID, now.Add(30*time.Minute))
	if !ok || !got.LastSeen.Equal(seen) || !got.Expires.Equal(seen.Add(time.Hour)) {
		t.Fatalf("after a restart: %+v, want LastSeen %v", got, seen)
	}
}

// FindHeld (HeldIn) ignores the name's case like Seen, but not the start ID.
func TestFindHeldIgnoresNameCase(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	s, _ := Open("")
	l, _ := s.GrantBy("acme/app", "Octo/Builder-A-s-1111", "shared", "#1", []string{"a/**"}, time.Hour, now)
	if got, ok := s.FindHeld("acme/app", " octo/BUILDER-a-s-1111 ", "#1", "shared", now); !ok || got.ID != l.ID {
		t.Fatalf("FindHeld in another case = %+v, %v; want the claim", got, ok)
	}
	if _, ok := s.FindHeld("acme/app", "octo/builder-a-s-2222", "#1", "shared", now); ok {
		t.Fatal("another run (start ID) found the claim, want none")
	}
	if _, ok := HeldIn(s.Active("acme/app", now), "OCTO/builder-a-s-1111", "#1", "token:other"); ok {
		t.Fatal("another holder found the claim, want none")
	}
}

// SeenEach gives each claim its own length, and leaves a claim it gives
// none as it is.
func TestSeenEachLengthPerClaim(t *testing.T) {
	s, _ := Open("")
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	a, _ := s.GrantBy("acme/app", "b1", "shared", "#1", []string{"a/**"}, 45*time.Minute, at)
	b, _ := s.GrantBy("acme/app", "b1", "shared", "#2", []string{"b/**"}, time.Hour, at)
	seen := at.Add(10 * time.Minute)
	n, err := s.SeenEach("acme/app", "b1", "shared", func(l Lease) time.Duration {
		if l.ID == a.ID {
			return l.Expires.Sub(l.LastNews())
		}
		return 0
	}, seen)
	if err != nil || n != 1 {
		t.Fatalf("SeenEach: %d, %v; want 1 claim changed", n, err)
	}
	if got, _ := s.Get(a.ID, seen); !got.LastSeen.Equal(seen) || !got.Expires.Equal(seen.Add(45*time.Minute)) {
		t.Fatalf("claim given a length: %+v", got)
	}
	if got, _ := s.Get(b.ID, seen); !got.Expires.Equal(b.Expires) || !got.LastSeen.Equal(b.LastSeen) {
		t.Fatalf("claim given none changed: %+v", got)
	}
	if n, _ := s.SeenEach("acme/app", "b1", "shared", nil, seen.Add(time.Hour/2)); n != 0 {
		t.Fatalf("no lengths: %d changed", n)
	}
}

func TestFixedPrefix(t *testing.T) {
	t.Parallel()
	for p, want := range map[string][]string{
		"a/b/c":     {"a", "b", "c"},
		"a/*/c":     {"a"},
		"**":        nil,
		"[.]github": nil,
		"a/b?.go":   {"a"},
	} {
		if got := FixedPrefix(p); !reflect.DeepEqual(got, want) {
			t.Errorf("FixedPrefix(%q) = %v, want %v", p, got, want)
		}
	}
}

// grantTask grants a one-hour claim on task, for agent, at the time at: the
// setup the end-record tests share.
func grantTask(t *testing.T, s *Store, at time.Time) func(agent, task string) Lease {
	return func(agent, task string) Lease {
		t.Helper()
		l, err := s.GrantBy("acme/app", agent, "token:k", task, []string{task + ".go"}, time.Hour, at)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
}
