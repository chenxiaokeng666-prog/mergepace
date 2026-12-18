package agenttoken

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"":                           DefaultName,
		"   ":                        DefaultName,
		"  laptop-1 ":                "laptop-1",
		"GitHub Actions launcher":    "GitHub Actions launcher",
		strings.Repeat("é", 60):      strings.Repeat("é", 60),
		"Ordinateur de Zoé (bureau)": "Ordinateur de Zoé (bureau)",
	} {
		got, err := CleanName(in)
		if err != nil || got != want {
			t.Errorf("CleanName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		strings.Repeat("a", 61),
		"two\nlines",
		"tab\there",
		"nul\x00",
		"bell\a",
		"turn‮ed",  // right-to-left override
		"isolate⁦", // left-to-right isolate
		"bad \xff utf-8",
	} {
		if got, err := CleanName(in); !errors.Is(err, ErrName) {
			t.Errorf("CleanName(%q) = %q, %v; want ErrName", in, got, err)
		}
	}
}

// A key keeps its name and a short ID from its nonce, never any of the key
// itself; a name that can't be kept refuses the key.
func TestAddNamed(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	reg := &Registry{}
	tok, c, _ := s.Make("acme/app", "octo", now)
	if err := reg.AddNamed(c, "  laptop-1 ", now); err != nil {
		t.Fatal(err)
	}
	got, _ := reg.Get(c.Nonce)
	if got.Name != "laptop-1" || got.Shown != c.Nonce[:ShownLen] || !got.LastUsed.IsZero() {
		t.Fatalf("kept %q shown %q used %v", got.Name, got.Shown, got.LastUsed)
	}
	if strings.Contains(tok, got.Shown) {
		t.Fatalf("shown ID %q appears in the key", got.Shown)
	}
	_, c2, _ := s.Make("acme/app", "octo", now)
	if err := reg.Add(c2, now); err != nil {
		t.Fatal(err)
	}
	if got, _ := reg.Get(c2.Nonce); got.Name != DefaultName || got.Shown == "" || got.Shown == c.Nonce[:ShownLen] {
		t.Fatalf("default: name %q shown %q", got.Name, got.Shown)
	}
	_, c3, _ := s.Make("acme/app", "octo", now)
	if err := reg.AddNamed(c3, "a\nb", now); !errors.Is(err, ErrName) {
		t.Fatalf("bad name: %v, want ErrName", err)
	}
	if _, ok := reg.Get(c3.Nonce); ok {
		t.Fatal("a key with a bad name was kept")
	}
}

// The last-used time follows successful checks, saved at most once per
// UsedEvery per key; a refused check doesn't count.
func TestLastUsedThrottled(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	kicks := 0
	reg := &Registry{Changed: func() { kicks++ }}
	tok, c, _ := s.Make("acme/app", "octo", now)
	gone, gc, _ := s.Make("acme/app", "octo", now)
	for _, cl := range []Claims{c, gc} {
		if err := reg.Add(cl, now); err != nil {
			t.Fatal(err)
		}
	}
	reg.Cancel(gc.Nonce, "octo", now)
	_, mark := reg.Unsaved(now)
	reg.Saved(mark)
	kicks = 0
	at := now.Add(time.Hour)
	for i := 0; i < 5; i++ {
		if _, err := reg.Check(s, tok, at.Add(time.Duration(i)*10*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := reg.Get(c.Nonce); !got.LastUsed.Equal(at) || kicks != 1 {
		t.Fatalf("after 5 checks within a minute: last used %v, %d saves; want %v, 1", got.LastUsed, kicks, at)
	}
	if list, _ := reg.Unsaved(at); len(list) != 1 || !list[0].LastUsed.Equal(at) {
		t.Fatalf("unsaved: %+v", list)
	}
	later := at.Add(UsedEvery)
	reg.Check(s, tok, later)
	if got, _ := reg.Get(c.Nonce); !got.LastUsed.Equal(later) || kicks != 2 {
		t.Fatalf("a minute later: %v, %d saves", got.LastUsed, kicks)
	}
	if _, err := reg.Check(s, gone, later.Add(time.Hour)); !errors.Is(err, ErrCancelled) {
		t.Fatal(err)
	}
	if got, _ := reg.Get(gc.Nonce); !got.LastUsed.IsZero() {
		t.Fatalf("a refused key's last used = %v", got.LastUsed)
	}

	// Restored from saved state: the latest time of either side stays.
	reg2 := &Registry{}
	reg2.Add(c, now)
	reg2.Restore([]Issued{{Nonce: c.Nonce, Repo: "acme/app", Issued: now, Expires: now.Add(Lifetime), Name: "x", LastUsed: later}})
	if got, _ := reg2.Get(c.Nonce); !got.LastUsed.Equal(later) || got.Name != DefaultName {
		t.Fatalf("restored: last used %v name %q", got.LastUsed, got.Name)
	}
}

// usedBackend is fakeBackend with Used and CancelRepo, as the database has.
type usedBackend struct {
	*fakeBackend
	writes int
}

func (u *usedBackend) Used(ctx context.Context, nonce string, at time.Time) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.fail != nil {
		return u.fail
	}
	t, ok := u.rows[nonce]
	if ok && (t.LastUsed.IsZero() || at.Sub(t.LastUsed) >= UsedEvery) {
		t.LastUsed = at
		u.rows[nonce] = t
		u.writes++
	}
	return nil
}

func (u *usedBackend) CancelRepo(ctx context.Context, repo, by string, byID int64, at time.Time) ([]string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.fail != nil {
		return nil, u.fail
	}
	var out []string
	for n, t := range u.rows {
		if t.Kind == "" && strings.EqualFold(t.Repo, repo) && t.Live(at) {
			t.Cancelled, t.CancelledBy, t.CancelledByID = at, by, byID
			u.rows[n] = t
			out = append(out, n)
		}
	}
	return out, nil
}

// With a database, two server copies checking one busy key write its
// last-used time once a minute between them.
func TestLastUsedSharedBackend(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	be := &usedBackend{fakeBackend: newFakeBackend()}
	a, b := &Registry{}, &Registry{}
	for _, r := range []*Registry{a, b} {
		if err := r.UseBackend(context.Background(), be, now); err != nil {
			t.Fatal(err)
		}
	}
	tok, c, _ := s.Make("acme/app", "octo", now)
	if err := a.Add(c, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		r := a
		if i%2 == 1 {
			r = b
		}
		if _, err := r.Check(s, tok, now.Add(time.Duration(i)*5*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if be.writes != 1 || !be.rows[c.Nonce].LastUsed.Equal(now) {
		t.Fatalf("%d writes, saved %v; want 1, %v", be.writes, be.rows[c.Nonce].LastUsed, now)
	}
	if got, _ := b.Get(c.Nonce); !got.LastUsed.Equal(now) {
		t.Fatalf("the other copy sees %v", got.LastUsed)
	}
	b.Check(s, tok, now.Add(UsedEvery))
	if be.writes != 2 {
		t.Fatalf("a minute later: %d writes, want 2", be.writes)
	}
}

// Cancel every key here: only that repository's access keys, refused at
// once; other repositories' keys, computers' and runs' keys keep working.
func TestCancelRepo(t *testing.T) {
	for _, tc := range []struct {
		name string
		be   func() Backend // nil: memory only
	}{
		{"memory", nil},
		{"database", func() Backend { return &usedBackend{fakeBackend: newFakeBackend()} }},
		{"database without CancelRepo", func() Backend { return newFakeBackend() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := NewSigner(key)
			now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
			kicks := 0
			reg := &Registry{Changed: func() { kicks++ }}
			var be Backend
			if tc.be != nil {
				be = tc.be()
				if err := reg.UseBackend(context.Background(), be, now); err != nil {
					t.Fatal(err)
				}
			}
			var here []string
			var cs []Claims
			for _, repo := range []string{"acme/app", "Acme/App", "acme/app"} {
				tok, c, _ := s.Make(repo, "octo", now)
				here, cs = append(here, tok), append(cs, c)
			}
			other, oc, _ := s.Make("acme/other", "octo", now)
			worker, wc, _ := s.MakeWorker([]string{"acme/app"}, RoleBuilder, "octo", 1, now)
			for _, c := range append(cs, oc, wc) {
				if err := reg.Add(c, now); err != nil {
					t.Fatal(err)
				}
			}
			at := now.Add(time.Hour)
			reg.Cancel(cs[2].Nonce, "octo", at) // already cancelled: doesn't count
			kicks = 0
			n, err := reg.CancelRepoBy("acme/APP", "admin", 7, at.Add(time.Minute))
			if err != nil || n != 2 {
				t.Fatalf("CancelRepo = %d, %v; want 2", n, err)
			}
			if kicks != 1 {
				t.Fatalf("Changed called %d times, want 1", kicks)
			}
			for i, tok := range here {
				if _, err := reg.Check(s, tok, at.Add(2*time.Minute)); !errors.Is(err, ErrCancelled) {
					t.Fatalf("key %d of acme/app: %v, want ErrCancelled", i, err)
				}
			}
			for _, tok := range []string{other, worker} {
				if _, err := reg.Check(s, tok, at.Add(2*time.Minute)); err != nil {
					t.Fatalf("another key: %v", err)
				}
			}
			if got, _ := reg.Get(cs[0].Nonce); got.CancelledBy != "admin" || got.CancelledByID != 7 {
				t.Fatalf("cancelled by %q (%d)", got.CancelledBy, got.CancelledByID)
			}
			if got, _ := reg.Get(cs[2].Nonce); got.CancelledBy != "octo" {
				t.Fatalf("the first cancel didn't stay: %q", got.CancelledBy)
			}
			if fb, ok := be.(*fakeBackend); ok {
				if fb.rows[cs[1].Nonce].Cancelled.IsZero() {
					t.Fatal("not written to the database")
				}
			}
			if n, err := reg.CancelRepo("acme/app", "admin", at.Add(3*time.Minute)); n != 0 || err != nil {
				t.Fatalf("again: %d, %v", n, err)
			}
		})
	}
}

// Before saved keys are read, nothing is cancelled (try again); with a
// database that can't be written, the keys held here are cancelled here
// and the answer says to try again.
func TestCancelRepoNotYet(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	reg := &Registry{}
	reg.WaitForSaved()
	if n, err := reg.CancelRepo("acme/app", "admin", now); n != 0 || !errors.Is(err, ErrNotRead) {
		t.Fatalf("waiting: %d, %v; want ErrNotRead", n, err)
	}

	be := &usedBackend{fakeBackend: newFakeBackend()}
	reg = &Registry{}
	reg.UseBackend(context.Background(), be, now)
	tok, c, _ := s.Make("acme/app", "octo", now)
	if err := reg.Add(c, now); err != nil {
		t.Fatal(err)
	}
	be.mu.Lock()
	be.fail = errors.New("connection refused")
	be.mu.Unlock()
	if _, err := reg.CancelRepo("acme/app", "admin", now.Add(time.Minute)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("database down: %v, want ErrUnavailable", err)
	}
	if got, _ := reg.Held(c.Nonce); got.Cancelled.IsZero() {
		t.Fatal("the key held here wasn't cancelled here")
	}
	be.mu.Lock()
	be.fail = nil
	be.mu.Unlock()
	list, _ := reg.Unsaved(now.Add(time.Minute))
	if len(list) != 1 || list[0].Cancelled.IsZero() {
		t.Fatalf("not left to be saved: %+v", list)
	}
	_ = tok
}

// Cancel every key here walks only that repository's own list (byRepo),
// so its work is bounded by that repository's keys: a key memory holds
// outside the list isn't looked at.
func TestCancelRepoUsesItsList(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	reg := &Registry{}
	_, c, _ := s.Make("acme/app", "octo", now)
	if err := reg.Add(c, now); err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		_, oc, _ := s.Make(fmt.Sprintf("acme/other-%d", i), "octo", now)
		if err := reg.Add(oc, now); err != nil {
			t.Fatal(err)
		}
	}
	// A key of acme/app that isn't on acme/app's list: only a walk over
	// every key would find it.
	reg.mu.Lock()
	stray := Issued{Nonce: "stray-nonce", Repo: "acme/app", Issued: now, Expires: now.Add(time.Hour)}
	reg.byNonce[stray.Nonce] = &stray
	reg.mu.Unlock()
	n, err := reg.CancelRepo("ACME/app", "admin", now.Add(time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("CancelRepo = %d, %v; want 1", n, err)
	}
	if got, _ := reg.Held(c.Nonce); got.Cancelled.IsZero() {
		t.Fatal("acme/app's key wasn't cancelled")
	}
	if got, _ := reg.Held(stray.Nonce); !got.Cancelled.IsZero() {
		t.Fatal("a key off acme/app's list was looked at")
	}
	for _, x := range reg.All(now.Add(time.Minute)) {
		if x.Repo != "acme/app" && !x.Cancelled.IsZero() {
			t.Fatalf("%s's key was cancelled", x.Repo)
		}
	}
}

// RepoName is the repository's name as its access keys keep it (the
// newest), whatever the case asked; "" when it has none held.
func TestRepoName(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	reg := &Registry{}
	if got := reg.RepoName("acme/app"); got != "" {
		t.Fatalf("no keys: %q", got)
	}
	_, old, _ := s.Make("acme/App", "octo", now)
	_, newer, _ := s.Make("Acme/App", "octo", now.Add(time.Minute))
	_, worker, _ := s.MakeWorker([]string{"ACME/APP"}, RoleBuilder, "octo", 1, now.Add(2*time.Minute))
	for _, c := range []Claims{old, newer, worker} {
		if err := reg.Add(c, now.Add(2*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	for _, asked := range []string{"acme/app", "ACME/APP", "Acme/App"} {
		if got := reg.RepoName(asked); got != "Acme/App" {
			t.Errorf("RepoName(%q) = %q, want Acme/App", asked, got)
		}
	}
	if got := reg.RepoName("acme/other"); got != "" {
		t.Fatalf("another repository: %q", got)
	}
	var nilReg *Registry
	if got := nilReg.RepoName("acme/app"); got != "" {
		t.Fatalf("nil registry: %q", got)
	}
}

// Keys saved before short IDs existed have none: they get theirs when
// they are read, from saved state at start or from the database later.
func TestShownFilledWhenRead(t *testing.T) {
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	old := func(nonce string) Issued {
		return Issued{Nonce: nonce, Repo: "acme/app", Issued: now, Expires: now.Add(time.Hour)}
	}
	reg := &Registry{}
	reg.WaitForSaved()
	reg.Restore([]Issued{old("restored-nonce"), {Nonce: "kept-nonce", Repo: "acme/app", Shown: "kept12", Issued: now, Expires: now.Add(time.Hour)}})
	if got, _ := reg.Held("restored-nonce"); got.Shown != "restor" {
		t.Fatalf("restored key: Shown %q, want restor", got.Shown)
	}
	if got, _ := reg.Held("kept-nonce"); got.Shown != "kept12" {
		t.Fatalf("a saved short ID changed: %q", got.Shown)
	}

	be := newFakeBackend()
	reg = &Registry{}
	if err := reg.UseBackend(context.Background(), be, now); err != nil {
		t.Fatal(err)
	}
	be.mu.Lock()
	be.rows["fromdb-nonce"] = old("fromdb-nonce")
	be.mu.Unlock()
	if got, ok := reg.Get("fromdb-nonce"); !ok || got.Shown != "fromdb" {
		t.Fatalf("read from the database: %+v %v, want Shown fromdb", got, ok)
	}
	// Read again over the key memory holds: still filled.
	if err := reg.Refresh(context.Background(), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, _ := reg.Held("fromdb-nonce"); got.Shown != "fromdb" {
		t.Fatalf("after a refresh: Shown %q", got.Shown)
	}
}
