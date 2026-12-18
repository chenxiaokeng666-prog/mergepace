package agenttoken

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// Two tokens are made and one is cancelled: after a restart (saved state
// read into a new registry), only the other still works.
func TestCancelOneTokenAcrossRestart(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	kicks := 0
	reg := &Registry{Changed: func() { kicks++ }}
	keep, kc, _ := s.Make("acme/app", "octo", now)
	gone, gc, _ := s.Make("acme/app", "octo", now.Add(time.Second))
	for _, c := range []Claims{kc, gc} {
		if err := reg.Add(c, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reg.Cancel(gc.Nonce, "admin", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if kicks != 3 {
		t.Fatalf("Changed called %d times, want 3", kicks)
	}
	if _, err := reg.Check(s, keep, now); err != nil {
		t.Fatalf("kept token before restart: %v", err)
	}
	if _, err := reg.Check(s, gone, now); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled token before restart: %v", err)
	}
	if live := reg.Live(now); len(live) != 1 || live[0].Nonce != kc.Nonce {
		t.Fatalf("live list: %+v", live)
	}

	saved := reg.All(now) // what the database keeps
	after := &Registry{}
	after.WaitForSaved()
	if _, err := after.Check(s, keep, now); !errors.Is(err, ErrNotRead) {
		t.Fatalf("before saved tokens are read: %v", err)
	}
	// (A queued cancel of a key never made cancels nothing on Restore.)
	if _, err := after.Cancel("never-made", "x", now); !errors.Is(err, ErrNotRead) {
		t.Fatalf("cancel before saved tokens are read: %v", err)
	}
	after.Restore(saved)
	if list, _ := after.Unsaved(now); len(list) != 0 {
		t.Fatalf("nothing new in memory, yet %d tokens to save", len(list))
	}
	if _, err := after.Check(s, keep, now); err != nil {
		t.Fatalf("kept token after restart: %v", err)
	}
	if _, err := after.Check(s, gone, now); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled token after restart: %v", err)
	}
	if got, _ := after.Get(gc.Nonce); got.CancelledBy != "admin" || got.By != "octo" || got.Repo != "acme/app" {
		t.Fatalf("restored token: %+v", got)
	}
}

// #1917: a cancel asked for before the saved tokens are read still answers
// ErrNotRead, and is applied as Restore reads the token: the key is never
// accepted, then or after. Past maxCancelQueue, a cancel isn't kept.
func TestCancelWhileWaitingIsQueued(t *testing.T) {
	t.Parallel()

	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	gone, gc, _ := s.Make("acme/app", "octo", now)
	keep, kc, _ := s.Make("acme/app", "octo", now.Add(time.Second))
	held, hc, _ := s.Make("acme/app", "octo", now.Add(2*time.Second))
	saved := func(c Claims) Issued {
		return Issued{Nonce: c.Nonce, Repo: c.Repo, Kind: c.Kind, By: c.By, Issued: now, Expires: now.Add(time.Hour)}
	}

	reg := &Registry{}
	if err := reg.Add(hc, now); err != nil { // held in memory before the wait
		t.Fatal(err)
	}
	reg.WaitForSaved()
	for _, c := range []Claims{gc, hc} {
		if _, err := reg.CancelBy(c.Nonce, "sign-in not finished", 7, now.Add(time.Minute)); !errors.Is(err, ErrNotRead) {
			t.Fatalf("cancel while waiting = %v, want ErrNotRead", err)
		}
	}
	// A second cancel keeps the first.
	reg.CancelBy(gc.Nonce, "later", 0, now.Add(2*time.Minute))
	for _, tok := range []string{gone, keep, held} {
		if _, err := reg.Check(s, tok, now); !errors.Is(err, ErrNotRead) {
			t.Fatalf("while waiting: %v, want ErrNotRead", err)
		}
	}
	reg.Restore([]Issued{saved(gc), saved(kc)})
	for _, tok := range []string{gone, held} {
		if _, err := reg.Check(s, tok, now); !errors.Is(err, ErrCancelled) {
			t.Fatalf("queued cancel after Restore: %v, want ErrCancelled", err)
		}
	}
	if got, _ := reg.Get(gc.Nonce); got.CancelledBy != "sign-in not finished" || got.CancelledByID != 7 || !got.Cancelled.Equal(now.Add(time.Minute)) {
		t.Fatalf("cancelled as %+v", got)
	}
	if _, err := reg.Check(s, keep, now); err != nil {
		t.Fatalf("a key nobody cancelled: %v", err)
	}
	// Saved next: the cancels are written to the database.
	list, _ := reg.Unsaved(now)
	toSave := map[string]bool{}
	for _, u := range list {
		toSave[u.Nonce] = !u.Cancelled.IsZero()
	}
	if !toSave[gc.Nonce] || !toSave[hc.Nonce] {
		t.Fatalf("cancels not to be saved: %+v", list)
	}
	// The queue is spent: a later wait starts empty.
	reg.WaitForSaved()
	reg.Restore([]Issued{saved(kc)})
	if _, err := reg.Check(s, keep, now); err != nil {
		t.Fatalf("after a second wait: %v", err)
	}

	// Bounded: past maxCancelQueue a cancel isn't kept.
	full := &Registry{}
	full.WaitForSaved()
	for i := range maxCancelQueue {
		full.CancelBy(fmt.Sprintf("n%d", i), "x", 0, now)
	}
	var logged strings.Builder
	full.Log = slog.New(slog.NewTextHandler(&logged, nil))
	if _, err := full.CancelBy(kc.Nonce, "x", 0, now); !errors.Is(err, ErrCancelNotQueued) || !errors.Is(err, ErrNotRead) {
		t.Fatalf("cancel past the cap = %v, want ErrCancelNotQueued (and ErrNotRead: try again)", err)
	}
	if !strings.Contains(logged.String(), "couldn't be queued") || strings.Contains(logged.String(), kc.Nonce) {
		t.Fatalf("logged %q: want the dropped cancel, without its key", logged.String())
	}
	// One already queued still answers ErrNotRead.
	if _, err := full.CancelBy("n0", "x", 0, now); errors.Is(err, ErrCancelNotQueued) || !errors.Is(err, ErrNotRead) {
		t.Fatalf("cancel already queued = %v, want ErrNotRead", err)
	}
	if len(full.cancelQueue) != maxCancelQueue {
		t.Fatalf("queue holds %d, want %d", len(full.cancelQueue), maxCancelQueue)
	}
}

// A cancel queued while waiting for a key the first read didn't return
// (another copy saved it after the read began, or saves it later) isn't
// lost: UseBackend writes it to the Backend, or the key gets it when it is
// read here later, and it is saved.
func TestQueuedCancelOfKeySavedAfterRead(t *testing.T) {
	t.Parallel()

	s, _ := NewSigner(key)
	now := time.Now()
	be := newFakeBackend()
	other := &Registry{} // another server copy, on the same database
	if err := other.UseBackend(context.Background(), be, now); err != nil {
		t.Fatal(err)
	}
	during, dc, _ := s.Make("acme/app", "octo", now)
	later, lc, _ := s.Make("acme/app", "octo", now.Add(time.Second))
	kept, kc, _ := s.Make("acme/app", "octo", now.Add(2*time.Second))

	r := &Registry{}
	r.WaitForSaved()
	be.mu.Lock()
	be.onRead = func() {
		// While r's first read runs: the other copy saves a key and r is
		// asked to cancel it and one not saved anywhere yet.
		for _, c := range []Claims{dc, kc} {
			if err := other.Add(c, now); err != nil {
				t.Error(err)
			}
		}
		saveAll(t, be, other, now)
		for _, c := range []Claims{dc, lc} {
			if _, err := r.CancelBy(c.Nonce, "sign-in refused", 7, now); !errors.Is(err, ErrNotRead) {
				t.Errorf("cancel while waiting = %v, want ErrNotRead", err)
			}
		}
	}
	be.mu.Unlock()
	if err := r.UseBackend(context.Background(), be, now); err != nil {
		t.Fatal(err)
	}
	// Written to the database: every copy refuses it.
	for name, reg := range map[string]*Registry{"here": r, "other copy": other} {
		if _, err := reg.Check(s, during, now); !errors.Is(err, ErrCancelled) {
			t.Fatalf("%s: key saved during the read = %v, want ErrCancelled", name, err)
		}
	}
	if got := be.rows[dc.Nonce]; got.CancelledBy != "sign-in refused" || got.CancelledByID != 7 {
		t.Fatalf("saved as %+v", got)
	}
	if _, err := r.Check(s, kept, now); err != nil {
		t.Fatalf("a key nobody cancelled: %v", err)
	}

	// Saved only after UseBackend: a check here reads it, applies the
	// cancel and marks it to be saved.
	if err := other.Add(lc, now); err != nil {
		t.Fatal(err)
	}
	saveAll(t, be, other, now)
	if _, err := r.Check(s, later, now); !errors.Is(err, ErrCancelled) {
		t.Fatalf("key saved after the read = %v, want ErrCancelled", err)
	}
	// The next save writes the cancel (as SaveTokens does).
	list, mark := r.Unsaved(now)
	for _, u := range list {
		if u.Nonce == lc.Nonce && !u.Cancelled.IsZero() {
			be.Cancel(context.Background(), u.Nonce, u.CancelledBy, u.CancelledByID, u.Cancelled)
		}
	}
	r.Saved(mark)
	if _, err := other.Check(s, later, now); !errors.Is(err, ErrCancelled) {
		t.Fatalf("other copy after the save: %v, want ErrCancelled", err)
	}
	if len(r.cancelQueue) != 0 {
		t.Fatalf("queue left: %v", r.cancelQueue)
	}

	// Refresh applies one too, and drops one whose key never shows up.
	r2 := &Registry{}
	r2.WaitForSaved()
	_, nc, _ := s.Make("acme/app", "octo", now.Add(3*time.Second))
	r2.CancelBy(nc.Nonce, "x", 0, now)
	r2.CancelBy("never", "x", 0, now)
	if err := r2.UseBackend(context.Background(), be, now); err != nil {
		t.Fatal(err)
	}
	if err := other.Add(nc, now); err != nil {
		t.Fatal(err)
	}
	saveAll(t, be, other, now)
	if err := r2.Refresh(context.Background(), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, _ := r2.Get(nc.Nonce); got.Cancelled.IsZero() {
		t.Fatal("Refresh didn't apply the queued cancel")
	}
	if _, ok := r2.cancelQueue["never"]; !ok {
		t.Fatal("a cancel whose key may still show up was dropped early")
	}
	if err := r2.Refresh(context.Background(), now.Add(cancelQueueKeep+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(r2.cancelQueue) != 0 {
		t.Fatalf("stale queued cancels kept: %v", r2.cancelQueue)
	}
}

func TestRestoreKeepsCancellationsFromBothSides(t *testing.T) {
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	exp := now.Add(Lifetime)
	a := Issued{Nonce: "a", Repo: "acme/app", Issued: now, Expires: exp}
	b := Issued{Nonce: "b", Repo: "acme/app", Issued: now, Expires: exp}
	reg := &Registry{}
	reg.Restore([]Issued{a, b})
	if _, err := reg.Cancel("a", "octo", now); err != nil {
		t.Fatal(err)
	}
	// The saved copy has "b" cancelled (by another run) and "a" still working.
	bc := b
	bc.Cancelled = now
	reg.Restore([]Issued{a, bc})
	// Only a is left to save: the saved copy already has b cancelled.
	if list, _ := reg.Unsaved(now); len(list) != 1 || list[0].Nonce != "a" || list[0].Cancelled.IsZero() {
		t.Fatalf("memory's cancel of a must stay to save: %+v", list)
	}
	for _, n := range []string{"a", "b"} {
		if got, _ := reg.Get(n); got.Cancelled.IsZero() {
			t.Errorf("%s should stay cancelled", n)
		}
	}
	if len(reg.Live(now)) != 0 {
		t.Fatal("no token should be live")
	}
	if _, err := reg.Cancel("missing", "octo", now); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown nonce: %v", err)
	}
}

// Removing a launcher cancels the start keys CI jobs got through it, and
// only those.
func TestCancelCIStarts(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	r := Repo{Name: "acme/app", Host: "github.com", ID: "4242"}
	kicks := 0
	reg := &Registry{Changed: func() { kicks++ }}
	gone1, c1, _ := s.MakeCIStart(r, "l-ci1", "s-00000000c1", RoleReviewer, "", now)
	gone2, c2, _ := s.MakeCIStart(r, "l-ci1", "s-00000000c2", RoleBuilder, "", now)
	other, c3, _ := s.MakeCIStart(r, "l-ci2", "s-00000000c3", RoleBuilder, "", now)
	plain, c4, _ := s.Make("acme/app", "octo", now)
	for _, c := range []Claims{c1, c2, c3, c4} {
		if err := reg.Add(c, now); err != nil {
			t.Fatal(err)
		}
	}
	kicks = 0
	n, err := reg.CancelCIStarts("l-ci1", "launcher removed", now.Add(time.Minute))
	if err != nil || n != 2 {
		t.Fatalf("CancelCIStarts = %d, %v; want 2", n, err)
	}
	if kicks != 1 {
		t.Fatalf("Changed called %d times, want 1", kicks)
	}
	for _, tok := range []string{gone1, gone2} {
		if _, err := reg.Check(s, tok, now.Add(2*time.Minute)); !errors.Is(err, ErrCancelled) {
			t.Fatalf("removed launcher's key: %v, want ErrCancelled", err)
		}
	}
	for _, tok := range []string{other, plain} {
		if _, err := reg.Check(s, tok, now.Add(2*time.Minute)); err != nil {
			t.Fatalf("other key: %v", err)
		}
	}
	if got, _ := reg.Get(c1.Nonce); got.CancelledBy != "launcher removed" {
		t.Fatalf("CancelledBy = %q", got.CancelledBy)
	}
	// Again: nothing more to cancel. (The checks above saved their
	// keys' last-used times, which kicks too.)
	kicks = 0
	if n, _ := reg.CancelCIStarts("l-ci1", "x", now.Add(3*time.Minute)); n != 0 || kicks != 0 {
		t.Fatalf("second CancelCIStarts = %d (kicks %d), want 0", n, kicks)
	}
	// Saved state not read yet: the keys read later are cancelled as
	// they are read, so none is missed.
	w := &Registry{}
	w.WaitForSaved()
	if _, err := w.CancelCIStarts("l-ci1", "launcher removed", now); err != nil {
		t.Fatalf("waiting: %v", err)
	}
	w.Restore([]Issued{{Nonce: c1.Nonce, Repo: c1.Repo, Kind: c1.Kind, Parent: c1.Parent, Expires: now.Add(time.Hour)},
		{Nonce: c3.Nonce, Repo: c3.Repo, Kind: c3.Kind, Parent: c3.Parent, Expires: now.Add(time.Hour)}})
	if got, _ := w.Get(c1.Nonce); got.Cancelled.IsZero() {
		t.Fatal("a removed launcher's key read after the removal still works")
	}
	if got, _ := w.Get(c3.Nonce); !got.Cancelled.IsZero() {
		t.Fatal("another launcher's key was cancelled")
	}
	// Too many launchers removed before the read to remember each: every
	// CI start key made before then is cancelled as it is read (fail
	// closed); later ones and other keys still work.
	w2 := &Registry{}
	w2.WaitForSaved()
	for i := range maxCIGone {
		if _, err := w2.CancelCIStarts(fmt.Sprintf("l-%d", i), "x", now); err != nil {
			t.Fatal(err)
		}
	}
	removed := now.Add(time.Minute)
	if _, err := w2.CancelCIStarts("l-more", "x", removed); err != nil {
		t.Fatalf("over maxCIGone: %v", err)
	}
	if _, err := w2.CancelCIStarts("l-more2", "x", now); err != nil {
		t.Fatalf("over maxCIGone, earlier: %v", err)
	}
	later, c5, _ := s.MakeCIStart(r, "l-ci2", "s-00000000c5", RoleBuilder, "", removed.Add(time.Minute))
	saved := func(c Claims, made time.Time) Issued {
		return Issued{Nonce: c.Nonce, Repo: c.Repo, Kind: c.Kind, Parent: c.Parent, Issued: made, Expires: now.Add(time.Hour)}
	}
	w2.Restore([]Issued{saved(c1, now), saved(c3, now), saved(c4, now), saved(c5, removed.Add(time.Minute))})
	for _, c := range []Claims{c1, c3} {
		got, _ := w2.Get(c.Nonce)
		if got.Cancelled.IsZero() || !got.Cancelled.Equal(removed) || got.CancelledBy != ciGoneAllBy {
			t.Fatalf("CI key made before the removals: %+v, want cancelled at %v", got, removed)
		}
	}
	for _, c := range []Claims{c4, c5} {
		if got, _ := w2.Get(c.Nonce); !got.Cancelled.IsZero() {
			t.Fatalf("key %s cancelled, want working", c.Nonce)
		}
	}
	if _, err := w2.Check(s, later, removed.Add(2*time.Minute)); err != nil {
		t.Fatalf("CI key made after the removals: %v", err)
	}
	if w2.ciGone != nil || w2.ciGoneAll != nil {
		t.Fatal("Restore kept the removed launchers")
	}
	var nilReg *Registry
	if n, err := nilReg.CancelCIStarts("l-ci1", "x", now); n != 0 || err != nil {
		t.Fatal("nil registry")
	}
}

// A rename or transfer moves the tokens made for the repository (by ID) to
// its new name, in the per-repository list too, and marks the ones left
// under the new name without an ID gone; other repositories' stay.
func TestRenameMovesTokensByID(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	kicks := 0
	r := &Registry{Changed: func() { kicks++ }}
	app := Repo{Name: "acme/app", Host: "github.com", ID: "42"}
	_, mine, _ := s.MakeFor(app, "octo", 1, false, now)
	_, other, _ := s.MakeFor(Repo{Name: "acme/web", Host: "github.com", ID: "7"}, "octo", 1, false, now)
	_, before, _ := s.Make("acme/new", "octo", now) // made for what had the name before, no ID
	_, w, _ := s.MakeWorkerFor([]Repo{{Name: "acme/web", Host: "github.com", ID: "7"}, app}, RoleBuilder, "octo", 1, now)
	for _, c := range []Claims{mine, other, before, w} {
		if err := r.Add(c, now); err != nil {
			t.Fatal(err)
		}
	}
	r.Saved(r.Version())
	kicks = 0

	if n := r.Rename("github.com", "42", "acme/new"); n != 3 {
		t.Fatalf("Rename changed %d tokens, want 3", n)
	}
	if kicks != 1 {
		t.Fatalf("Changed called %d times, want 1", kicks)
	}
	if got, _ := r.Get(mine.Nonce); got.Repo != "acme/new" || got.RepoID != "42" {
		t.Errorf("renamed repository's token: %+v", got)
	}
	if got, _ := r.Get(other.Nonce); got.Repo != "acme/web" {
		t.Errorf("another repository's token moved: %+v", got)
	}
	if got, _ := r.Get(before.Nonce); got.Repo != "acme/new" || got.RepoID != RepoIDGone || got.Host != "github.com" {
		t.Errorf("token left under the new name without an ID: %+v", got)
	}
	if got, _ := r.Get(w.Nonce); fmt.Sprint(got.Repos) != "[acme/web acme/new]" || fmt.Sprint(got.RepoIDs) != "[7 42]" {
		t.Errorf("worker key: %+v", got)
	}
	if list, _ := r.Unsaved(now); len(list) != 3 {
		t.Errorf("%d tokens to save, want 3", len(list))
	}
	r.mu.Lock()
	if _, ok := r.byRepo["acme/app"]; ok {
		t.Errorf("the old name still has a per-repository list: %v", r.byRepo)
	}
	if got := len(r.byRepo["acme/new"]); got != 2 {
		t.Errorf("the new name lists %d tokens, want 2: %v", got, r.byRepo)
	}
	r.mu.Unlock()

	// Again, or for an unknown, gone or other host's ID: nothing changes.
	for _, c := range [][3]string{{"github.com", "42", "acme/new"}, {"github.com", "99", "acme/x"},
		{"ghe.example.com", "42", "acme/y"}, {"github.com", RepoIDGone, "acme/z"}, {"", "", "acme/z"}} {
		if n := r.Rename(c[0], c[1], c[2]); n != 0 {
			t.Errorf("Rename%v changed %d tokens", c, n)
		}
	}
	var nilReg *Registry
	if nilReg.Rename("github.com", "42", "acme/new") != 0 {
		t.Error("nil registry renamed something")
	}
}

// A launcher removed while the database can't be written: its CI start
// keys are cancelled here and kept to be saved, and the answer says so
// (ErrUnavailable), since the other copies may still take them until the
// save. Once the database answers, the next full read cancels them there
// too, other copies' keys included.
func TestCancelCIStartsDatabaseDown(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Now()
	be, a, b := twoCopies(t, now)
	r := Repo{Name: "acme/app", Host: "github.com", ID: "42"}
	tokA, ca, _ := s.MakeCIStart(r, "l-1", "s-a", RoleBuilder, "", now)
	tokB, cb, _ := s.MakeCIStart(r, "l-1", "s-b", RoleBuilder, "", now)
	if err := a.Add(ca, now); err != nil {
		t.Fatal(err)
	}
	if err := b.Add(cb, now); err != nil {
		t.Fatal(err)
	}
	be.setFail(errors.New("connection refused"))
	n, err := a.CancelCIStarts("l-1", "launcher l-1 removed", now)
	if !errors.Is(err, ErrUnavailable) || n != 1 {
		t.Fatalf("CancelCIStarts with the database down: %d %v, want 1 and ErrUnavailable", n, err)
	}
	if list, _ := a.Unsaved(now); len(list) != 1 || list[0].Nonce != ca.Nonce || list[0].Cancelled.IsZero() {
		t.Fatalf("the cancel isn't kept to be saved: %+v", list)
	}
	be.setFail(nil)
	if err := a.Refresh(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if list, _ := a.Unsaved(now); len(list) != 2 {
		t.Fatalf("after the full read, %d keys to save, want both", len(list))
	}
	// The save writes them; until then the database still has them
	// working, which is why the answer was ErrUnavailable.
	list, mark := a.Unsaved(now)
	for _, k := range list {
		if _, _, err := be.Cancel(context.Background(), k.Nonce, k.CancelledBy, 0, k.Cancelled); err != nil {
			t.Fatal(err)
		}
	}
	a.Saved(mark)
	for _, tok := range []string{tokA, tokB} {
		if _, err := b.Check(s, tok, now); !errors.Is(err, ErrCancelled) {
			t.Fatalf("a removed launcher's key on the other copy: %v, want ErrCancelled", err)
		}
	}
}

// A key held only here (made before the database was read, and its first
// save failed) isn't in the database yet: cancelling it cancels it here,
// keeps it to be saved and answers ErrUnavailable, since the other copies
// don't refuse it until that save. Once saved, cancelling again succeeds.
func TestCancelKeyHeldOnlyHere(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Now()
	be := newFakeBackend()
	a := &Registry{}
	_, c, _ := s.Make("acme/app", "octo", now)
	if err := a.Add(c, now); err != nil { // memory only: no database yet
		t.Fatal(err)
	}
	if err := a.UseBackend(context.Background(), be, now); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Cancel(c.Nonce, "admin", now); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("cancelling a key only held here: %v, want ErrUnavailable", err)
	}
	list, mark := a.Unsaved(now)
	if len(list) != 1 || list[0].Cancelled.IsZero() {
		t.Fatalf("the cancel isn't kept to be saved: %+v", list)
	}
	// The save writes it, cancelled.
	be.mu.Lock()
	be.rows[c.Nonce] = list[0]
	be.mu.Unlock()
	a.Saved(mark)
	if got, err := a.Cancel(c.Nonce, "admin", now); err != nil || got.Cancelled.IsZero() {
		t.Fatalf("cancelling it again once saved: %+v %v", got, err)
	}
	if _, err := a.Cancel("no-such-key", "admin", now); !errors.Is(err, ErrUnknown) {
		t.Fatalf("an unknown key: %v, want ErrUnknown", err)
	}
}
