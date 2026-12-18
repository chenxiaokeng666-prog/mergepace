package agenttoken

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestRegistryLimitsAndNil(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	reg := &Registry{}
	for i := 0; i < MaxPerRepo; i++ {
		_, c, _ := s.Make("acme/app", "octo", now)
		if err := reg.Add(c, now); err != nil {
			t.Fatalf("token %d: %v", i, err)
		}
	}
	_, c, _ := s.Make("Acme/App", "octo", now)
	if err := reg.Add(c, now); !errors.Is(err, ErrRepoFull) {
		t.Fatalf("one too many: %v", err)
	}
	_, o, _ := s.Make("other/x", "octo", now)
	if err := reg.Add(o, now); err != nil {
		t.Fatalf("another repository: %v", err)
	}
	// Cancelled tokens still count: making and cancelling over and over
	// can't fill the server.
	if _, err := reg.Cancel(reg.Live(now)[1].Nonce, "octo", now); err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(c, now); !errors.Is(err, ErrRepoFull) {
		t.Fatalf("after a cancel: %v, want ErrRepoFull", err)
	}
	// Once they expire, the repository can make tokens again, and expired
	// tokens aren't listed or saved.
	later := now.Add(Lifetime)
	if len(reg.Live(later)) != 0 || len(reg.All(later)) != 0 {
		t.Fatal("expired tokens listed")
	}
	if list, _ := reg.Unsaved(later); len(list) != 0 {
		t.Fatal("expired tokens to save")
	}
	_, c2, _ := s.Make("acme/app", "octo", later)
	if err := reg.Add(c2, later); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	if _, ok := reg.Get(c.Nonce); ok {
		t.Fatal("refused token kept")
	}

	var none *Registry
	tok, _, _ := s.Make("acme/app", "", now)
	// No list of keys made: a key is refused, never taken on its
	// signature alone (fail closed).
	if _, err := none.Check(s, tok, now); !errors.Is(err, ErrNotListed) {
		t.Fatalf("nil registry: %v, want ErrNotListed", err)
	}
	if _, err := none.CheckFor(s, tok, "acme/app", "", "", now); !errors.Is(err, ErrNotListed) {
		t.Fatalf("nil registry, CheckFor: %v, want ErrNotListed", err)
	}
	// A bad token still gets its own refusal.
	if _, err := none.Check(s, "mpt_nope", now); !errors.Is(err, ErrMalformed) {
		t.Fatalf("nil registry, bad token: %v, want ErrMalformed", err)
	}
	if err := none.Add(c, now); err != nil || none.Waiting() || none.Live(now) != nil {
		t.Fatal("nil registry should hold nothing")
	}
	if _, err := none.Cancel("a", "b", now); !errors.Is(err, ErrUnknown) {
		t.Fatal("nil registry cancel")
	}
}

// A change made after Unsaved stays to be saved; Saved clears only what
// was written.
func TestUnsavedAndSaved(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	reg := &Registry{}
	_, a, _ := s.Make("acme/app", "octo", now)
	_, b, _ := s.Make("acme/app", "octo", now)
	reg.Add(a, now)
	list, mark := reg.Unsaved(now)
	if len(list) != 1 {
		t.Fatalf("unsaved: %+v", list)
	}
	reg.Add(b, now)                  // made while the first save runs
	reg.Cancel(a.Nonce, "octo", now) // and a cancel too
	reg.Saved(mark)
	list, mark = reg.Unsaved(now)
	if len(list) != 2 {
		t.Fatalf("changes after Unsaved were dropped: %+v", list)
	}
	reg.Saved(mark)
	if list, _ := reg.Unsaved(now); len(list) != 0 {
		t.Fatalf("still unsaved: %+v", list)
	}
}

// Restore and a cancel racing: the cancel is never lost.
func TestRestoreRacingCancel(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 50; i++ {
		reg := &Registry{}
		_, c, _ := s.Make("acme/app", "octo", now)
		reg.Add(c, now)
		_, mark := reg.Unsaved(now)
		reg.Saved(mark)
		saved := reg.All(now)
		done := make(chan struct{})
		go func() { reg.Cancel(c.Nonce, "octo", now); close(done) }()
		reg.Restore(saved)
		<-done
		got, _ := reg.Get(c.Nonce)
		list, _ := reg.Unsaved(now)
		if got.Cancelled.IsZero() || len(list) != 1 || list[0].Cancelled.IsZero() {
			t.Fatalf("cancel lost: %+v unsaved %+v", got, list)
		}
	}
}

func TestSetLostAdminAndRestore(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	s, _ := NewSigner(key)
	_, c, _ := s.MakeOwned("acme/app", "octo", 7, now)
	r := &Registry{}
	changes := 0
	r.Changed = func() { changes++ }
	r.Add(c, now)
	if got := r.SetLostAdmin(c.Nonce, now); !got.Equal(now) || changes != 2 {
		t.Fatalf("first loss: %v, %d changes", got, changes)
	}
	// Seen again later: the first time stays, nothing to save.
	if got := r.SetLostAdmin(c.Nonce, now.Add(time.Hour)); !got.Equal(now) || changes != 2 {
		t.Fatalf("second loss: %v, %d changes", got, changes)
	}
	// A saved copy with an earlier time wins; the owned flag is kept.
	r.Restore([]Issued{{Nonce: c.Nonce, Repo: c.Repo, Owned: true, LostAdmin: now.Add(-time.Hour), Expires: now.Add(time.Hour)}})
	if got, _ := r.Get(c.Nonce); !got.Owned || !got.LostAdmin.Equal(now.Add(-time.Hour)) {
		t.Fatalf("after restore: %+v", got)
	}
	// Admin again clears it; unknown tokens give zero.
	if got := r.SetLostAdmin(c.Nonce, time.Time{}); !got.IsZero() {
		t.Fatalf("cleared: %v", got)
	}
	if got := r.SetLostAdmin("nope", now); !got.IsZero() {
		t.Fatalf("unknown: %v", got)
	}
}

func TestWorkerAndStartKeyRules(t *testing.T) {
	now := time.Now()
	s, _ := NewSigner(key)
	for name, repos := range map[string][]string{"none": nil, "too many": make([]string, MaxWorkerRepos+1)} {
		if _, _, err := s.MakeWorker(repos, RoleBuilder, "octo", 1, now); !errors.Is(err, ErrWorkerKey) {
			t.Errorf("%s repositories: %v", name, err)
		}
	}
	if _, _, err := s.MakeWorker([]string{"acme/app"}, "admin", "octo", 1, now); !errors.Is(err, ErrWorkerKey) {
		t.Errorf("bad role: %v", err)
	}
	wtok, w, _ := s.MakeWorker([]string{"acme/app"}, RoleBuilder, "octo", 1, now)
	if _, _, err := s.MakeStart(w, "acme/other", "s-0000abcd", now); !errors.Is(err, ErrWorkerKey) {
		t.Errorf("start key outside the worker key: %v", err)
	}
	// Unknown kinds and malformed worker or start claims are refused.
	for _, c := range []Claims{
		{Kind: "boss", Repo: "acme/app", Expires: now.Add(time.Hour).Unix()},
		{Kind: KindWorker, Repo: "acme/app", Repos: []string{"acme/app"}, Role: RoleBuilder, Expires: now.Add(time.Hour).Unix()},
		{Kind: KindStart, Repo: "acme/app", Role: RoleBuilder, Expires: now.Add(time.Hour).Unix()},
	} {
		tok, _, _ := s.seal(c)
		if _, err := s.Check(tok, now); !errors.Is(err, ErrMalformed) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	r := &Registry{}
	stok, st, _ := s.MakeStart(w, "acme/app", "s-0000abcd", now)
	r.Add(st, now)
	// Its worker key isn't listed: refused.
	if _, err := r.Check(s, stok, now); !errors.Is(err, ErrCancelled) {
		t.Fatalf("start key without its worker key: %v", err)
	}
	r.Add(w, now)
	if _, err := r.Check(s, stok, now); err != nil {
		t.Fatalf("start key: %v", err)
	}
	// After a restart with the worker key cancelled: refused.
	r.Cancel(w.Nonce, "octo", now)
	after := &Registry{}
	after.WaitForSaved()
	after.Restore(r.All(now))
	if _, err := after.Check(s, stok, now); !errors.Is(err, ErrCancelled) {
		t.Fatalf("after restore, worker key cancelled: %v", err)
	}
	if _, err := after.Check(s, wtok, now); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled worker key: %v", err)
	}
	// At most MaxLiveStarts working start keys per worker key and repository.
	_, w2, _ := s.MakeWorker([]string{"acme/app"}, RoleBuilder, "octo", 1, now)
	r.Add(w2, now)
	for i := 0; i < MaxLiveStarts; i++ {
		_, c, _ := s.MakeStart(w2, "acme/app", fmt.Sprintf("s-0000%04x", i), now)
		if err := r.Add(c, now); err != nil {
			t.Fatal(err)
		}
	}
	_, c, _ := s.MakeStart(w2, "acme/app", "s-0000ffff", now)
	if err := r.Add(c, now); !errors.Is(err, ErrTooManyStarts) {
		t.Fatalf("start key over the limit: %v", err)
	}
	// Ended start keys count towards MaxRecentStarts until they expire.
	_, w3, _ := s.MakeWorker([]string{"acme/app"}, RoleBuilder, "octo", 1, now)
	r.Add(w3, now)
	for i := 0; i < MaxRecentStarts; i++ {
		_, c, _ := s.MakeStart(w3, "acme/app", fmt.Sprintf("s-1000%04x", i), now)
		if err := r.Add(c, now); err != nil {
			t.Fatalf("start key %d: %v", i, err)
		}
		r.Cancel(c.Nonce, "claim given back", now)
	}
	_, c, _ = s.MakeStart(w3, "acme/app", "s-2000ffff", now)
	if err := r.Add(c, now); !errors.Is(err, ErrTooManyStarts) {
		t.Fatalf("start key after %d made and ended: %v", MaxRecentStarts, err)
	}
	if err := r.Add(c, now.Add(StartLifetime)); err != nil {
		t.Fatalf("once the old ones expired: %v", err)
	}
	// Start keys never use up the repository's keys (the three worker
	// keys count; their start keys don't).
	for i := 0; i < MaxPerRepo-3; i++ {
		_, c, _ := s.Make("acme/app", "octo", now)
		if err := r.Add(c, now); err != nil {
			t.Fatalf("access key %d with start keys present: %v", i, err)
		}
	}
}

// #390: a token's maker is its maker's account ID. A renamed login keeps
// its tokens; whoever takes over an old login doesn't get them. A token
// saved before IDs were kept compares logins until it expires.
func TestMadeByAccountID(t *testing.T) {
	withID := Issued{By: "octo", MakerID: 1}
	old := Issued{By: "octo"}
	for _, c := range []struct {
		name  string
		t     Issued
		id    int64
		login string
		want  bool
	}{
		{"the maker", withID, 1, "octo", true},
		{"the maker, renamed", withID, 1, "octocat", true},
		{"someone who took over the login", withID, 2, "octo", false},
		{"no ID", withID, 0, "octo", false},
		{"old token, the same login in another case", old, 2, "OCTO", true},
		{"old token, another login", old, 1, "octocat", false},
		{"no sign-in", Issued{}, 0, "", false},
	} {
		if got := c.t.MadeBy(c.id, c.login); got != c.want {
			t.Errorf("%s: MadeBy = %v, want %v", c.name, got, c.want)
		}
	}
}

// CancelBy keeps who cancelled the token by account ID; a second cancel
// keeps the first.
func TestCancelByKeepsAccountID(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	reg := &Registry{}
	_, c, _ := s.MakeBy("acme/app", "octo", 1, now)
	if err := reg.Add(c, now); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.CancelBy(c.Nonce, "admin", 7, now); err != nil {
		t.Fatal(err)
	}
	reg.CancelBy(c.Nonce, "other", 8, now.Add(time.Minute))
	if got, _ := reg.Get(c.Nonce); got.CancelledBy != "admin" || got.CancelledByID != 7 || !got.Cancelled.Equal(now) {
		t.Fatalf("cancelled: %+v", got)
	}
	after := &Registry{}
	after.Restore(reg.All(now))
	if got, _ := after.Get(c.Nonce); got.CancelledByID != 7 {
		t.Fatalf("restored: %+v, want CancelledByID 7", got)
	}
}
