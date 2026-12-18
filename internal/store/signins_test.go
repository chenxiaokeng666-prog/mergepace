package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/auth"
	"github.com/mergepace/mergepace/internal/oauth"
)

func TestSignInSessions(t *testing.T) {
	t.Parallel()

	db, ctx := testDB(t), context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 3; i++ {
		s := auth.SavedSession{ID: fmt.Sprint("s", i), User: auth.User{Login: "octo", ID: 1}, Token: []byte{1, 2, 3},
			Created: now.Add(time.Duration(i) * time.Second), Expires: now.Add(time.Hour), Identity: ghIdentity(1, "octo")}
		if _, err := db.SaveSignIn(ctx, s, 2); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, _ := db.LoadSignIn(ctx, "s0", now); ok {
		t.Fatal("the oldest session over the per-account limit was kept")
	}
	got, ok, err := db.LoadSignIn(ctx, "s2", now)
	if err != nil || !ok || got.User.Login != "octo" || string(got.Token) != "\x01\x02\x03" {
		t.Fatalf("load: %v %v %+v", ok, err, got)
	}
	if _, ok, _ := db.LoadSignIn(ctx, "s2", now.Add(2*time.Hour)); ok {
		t.Fatal("an ended session loaded")
	}
	db.DeleteSignIn(ctx, "s2")
	if _, ok, _ := db.LoadSignIn(ctx, "s2", now); ok {
		t.Fatal("a deleted session loaded")
	}

	if err := db.SavePasswordSession(ctx, "p1", []byte("k"), now.Add(time.Hour), 1); err != nil {
		t.Fatal(err)
	}
	db.SavePasswordSession(ctx, "p2", []byte("k"), now.Add(2*time.Hour), 1)
	if _, _, ok, _ := db.PasswordSession(ctx, "p1", now); ok {
		t.Fatal("over the limit, the session ending first stays")
	}
	if pw, exp, ok, _ := db.PasswordSession(ctx, "p2", now); !ok || string(pw) != "k" || !exp.Equal(now.Add(2*time.Hour)) {
		t.Fatal("password session not read back")
	}

	for i := 0; i < 2; i++ {
		err := db.UpdatePasswordTries(ctx, "192.0.2.1", 0, func(tr *PasswordTries) bool {
			tr.Times = append(tr.Times, now)
			tr.Blocked = now.Add(time.Minute)
			return true
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	db.UpdatePasswordTries(ctx, "192.0.2.1", 0, func(tr *PasswordTries) bool {
		if len(tr.Times) != 2 || !tr.Blocked.Equal(now.Add(time.Minute)) {
			t.Fatalf("tries: %+v", tr)
		}
		return false
	})
}

func TestCodesAndKeysOnce(t *testing.T) {
	t.Parallel()

	db, ctx := testDB(t), context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if err := db.KeepCLICode(ctx, CLICode{ID: "c1", Tokens: []byte("t"), Challenge: "ch", Expires: now.Add(time.Minute)}, 1, now); err != nil {
		t.Fatal(err)
	}
	if err := db.KeepCLICode(ctx, CLICode{ID: "c2", Tokens: []byte("t"), Expires: now.Add(time.Minute)}, 1, now); !errors.Is(err, ErrFull) {
		t.Fatalf("over the limit: %v", err)
	}
	if c, ok, _ := db.TakeCLICode(ctx, "c1"); !ok || c.Challenge != "ch" {
		t.Fatal("code not taken")
	}
	if _, ok, _ := db.TakeCLICode(ctx, "c1"); ok {
		t.Fatal("code taken twice")
	}

	d := DeviceCode{ID: "d1", UserCode: "BCDFGHJK", Machine: "box", From: "192.0.2.1", Asked: now, Expires: now.Add(10 * time.Minute), Interval: 5 * time.Second}
	if taken, err := db.StartDevice(ctx, d, 10, now); taken || err != nil {
		t.Fatal(taken, err)
	}
	d2 := d
	d2.ID = "d2"
	if taken, _ := db.StartDevice(ctx, d2, 10, now); !taken {
		t.Fatal("a user code in use was handed out again")
	}
	if got, ok, _ := db.DeviceByUserCode(ctx, "BCDFGHJK", now); !ok || got.Machine != "box" || got.Interval != 5*time.Second {
		t.Fatalf("by user code: %+v", got)
	}
	found, _ := db.PollDevice(ctx, "d1", now, func(dc *DeviceCode) bool {
		dc.LastPoll, dc.Interval = now, 10*time.Second
		return false
	})
	if !found {
		t.Fatal("poll: not found")
	}
	if ok, _ := db.ApproveDevice(ctx, "d1", []byte("keys"), now); !ok {
		t.Fatal("not approved")
	}
	if ok, _ := db.ApproveDevice(ctx, "d1", []byte("other"), now); ok {
		t.Fatal("approved twice")
	}
	var got []byte
	db.PollDevice(ctx, "d1", now, func(dc *DeviceCode) bool {
		if dc.Interval != 10*time.Second || !dc.LastPoll.Equal(now) {
			t.Fatalf("poll not saved: %+v", dc)
		}
		got = dc.Tokens
		return true
	})
	if string(got) != "keys" {
		t.Fatalf("keys %q", got)
	}
	if found, _ := db.PollDevice(ctx, "d1", now, func(*DeviceCode) bool { return false }); found {
		t.Fatal("keys handed out twice")
	}

	since := now.Add(-time.Minute)
	for i := 0; i < 3; i++ {
		ok, err := db.AddDeviceCount(ctx, "ask", "192.0.2.1", 2, 0, since, now)
		if err != nil || ok != (i < 2) {
			t.Fatalf("count %d: %v %v", i, ok, err)
		}
	}
	if n, _ := db.DeviceCount(ctx, "ask", "192.0.2.1", since); n != 2 {
		t.Fatalf("counted %d", n)
	}
	if err := db.DropDeviceCount(ctx, "ask", "192.0.2.1", now); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.DeviceCount(ctx, "ask", "192.0.2.1", since); n != 1 {
		t.Fatalf("after giving one back: %d", n)
	}
	db.AddDeviceCount(ctx, "ask", "192.0.2.1", 2, 0, since, now)
	for i := 0; i < 3; i++ {
		db.AddDeviceNotice(ctx, "id:1", fmt.Sprint("note ", i), 2, now.Add(time.Duration(i)*time.Second))
	}
	if n, _ := db.TakeDeviceNotices(ctx, "id:1"); len(n) != 2 || n[0] != "note 0" {
		t.Fatalf("notes %v", n)
	}
	if n, _ := db.TakeDeviceNotices(ctx, "id:1"); len(n) != 0 {
		t.Fatal("notes shown twice")
	}

	k := NewKey{ID: "k1", Token: []byte("t"), KeyExpires: now.Add(time.Hour), Repo: "acme/app", Login: "octo", UserID: 1, Made: now}
	if err := db.KeepNewKey(ctx, k, 10); err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := db.GetNewKey(ctx, "k1"); !ok || got.Repo != "acme/app" || got.UserID != 1 {
		t.Fatalf("new key %+v", got)
	}
	if ok, _ := db.DeleteNewKey(ctx, "k1"); !ok {
		t.Fatal("not taken")
	}
	if ok, _ := db.DeleteNewKey(ctx, "k1"); ok {
		t.Fatal("taken twice")
	}
}

func TestOAuthBackend(t *testing.T) {
	t.Parallel()

	db, ctx := testDB(t), context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	grant := func(i int) oauth.Grant {
		return oauth.Grant{User: 1, Gen: 1, Created: now.Add(time.Duration(i) * time.Second), Expires: now.Add(time.Hour)}
	}
	// Three codes, each making a grant: the code limit is 3, the grant
	// limit 2.
	for i := 0; i < 3; i++ {
		if err := db.SpendCode(ctx, fmt.Sprint("c", i), now.Add(time.Minute), fmt.Sprint("g", i), grant(i), now, 3, 2); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SpendCode(ctx, "c9", now.Add(time.Minute), "g9", grant(9), now, 3, 2); !errors.Is(err, oauth.ErrTooManyCodes) {
		t.Fatalf("over the limit: %v", err)
	}
	if _, found, _ := db.Grant(ctx, "g9", now); found {
		t.Fatal("a grant was added for a refused code")
	}
	if found, _ := db.UpdateGrant(ctx, "g0", now, func(*oauth.Grant) bool { return false }); found {
		t.Fatal("the oldest grant over the limit was kept")
	}
	db.UpdateGrant(ctx, "g2", now, func(g *oauth.Grant) bool { g.Gen, g.Last, g.LastAt = 2, []byte("x"), now; return true })
	db.UpdateGrant(ctx, "g2", now, func(g *oauth.Grant) bool {
		if g.Gen != 2 || string(g.Last) != "x" || !g.LastAt.Equal(now) {
			t.Fatalf("grant not saved: %+v", g)
		}
		return false
	})
	// Grant only reads: the same row, unknown or expired ones not found,
	// and it waits for no lock another check or refresh holds.
	if g, found, err := db.Grant(ctx, "g2", now); err != nil || !found || g.User != 1 || g.Gen != 2 || string(g.Last) != "x" || !g.LastAt.Equal(now) || g.Ended {
		t.Fatalf("Grant(g2) = %+v, %t, %v", g, found, err)
	}
	for _, c := range []struct {
		id  string
		now time.Time
	}{{"g0", now}, {"nope", now}, {"g2", now.Add(time.Hour)}} {
		if _, found, err := db.Grant(ctx, c.id, c.now); err != nil || found {
			t.Fatalf("Grant(%s) at %v: found %t, %v", c.id, c.now, found, err)
		}
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT 1 FROM oauth_grants WHERE id = 'g2' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	// Far longer than a plain read needs: only a Grant that really waits
	// for the lock reaches it, so a busy runner under -race can't trip it.
	quick, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, found, err := db.Grant(quick, "g2", now); err != nil || !found {
		t.Fatalf("Grant waited for a locked row: %t, %v", found, err)
	}
}

// #1646: a code used a second time is refused and ends the grant made
// from its first use, also when both uses arrive at once; a code is never
// spent without its grant.
func TestOAuthCodeReuseEndsGrant(t *testing.T) {
	t.Parallel()

	db, ctx := testDB(t), context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	g := oauth.Grant{User: 1, Gen: 1, Created: now, Expires: now.Add(time.Hour)}
	if err := db.SpendCode(ctx, "a", now.Add(time.Minute), "ga", g, now, 50, 20); err != nil {
		t.Fatal(err)
	}
	if err := db.SpendCode(ctx, "a", now.Add(time.Minute), "ga2", g, now, 50, 20); !errors.Is(err, oauth.ErrCodeUsed) {
		t.Fatalf("used twice: %v", err)
	}
	if got, found, err := db.Grant(ctx, "ga", now); err != nil || !found || !got.Ended {
		t.Fatalf("the first use's grant after a second use: %+v, %t, %v; want ended", got, found, err)
	}
	if _, found, _ := db.Grant(ctx, "ga2", now); found {
		t.Fatal("the second use added a grant")
	}

	// Both uses at once: one wins, and the grant it made ends.
	const tries = 6
	var wg sync.WaitGroup
	errs := make([]error, tries)
	for i := range tries {
		wg.Go(func() {
			errs[i] = db.SpendCode(ctx, "b", now.Add(time.Minute), fmt.Sprint("gb", i), g, now, 50, 20)
		})
	}
	wg.Wait()
	won := -1
	for i, err := range errs {
		switch {
		case err == nil && won >= 0:
			t.Fatal("one code was spent twice")
		case err == nil:
			won = i
		case !errors.Is(err, oauth.ErrCodeUsed):
			t.Fatal(err)
		}
	}
	if won < 0 {
		t.Fatal("no use of the code worked")
	}
	if got, found, err := db.Grant(ctx, fmt.Sprint("gb", won), now); err != nil || !found || !got.Ended {
		t.Fatalf("the winning grant after racing uses: %+v, %t, %v; want ended", got, found, err)
	}

	// The grant can't be saved (its ID is taken): the code isn't spent
	// either, so it still works afterwards.
	if err := db.SpendCode(ctx, "c", now.Add(time.Minute), "ga", g, now, 50, 20); err == nil || errors.Is(err, oauth.ErrCodeUsed) {
		t.Fatalf("saving a grant failed, yet: %v", err)
	}
	if err := db.SpendCode(ctx, "c", now.Add(time.Minute), "gc", g, now, 50, 20); err != nil {
		t.Fatalf("a code was spent without its grant: %v", err)
	}
	// A code used before codes recorded their grant ends nothing.
	if _, err := db.pool.Exec(ctx, `INSERT INTO oauth_codes (id, user_id, expires) VALUES ('old', 1, $1)`, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := db.SpendCode(ctx, "old", now.Add(time.Minute), "gold", g, now, 50, 20); !errors.Is(err, oauth.ErrCodeUsed) {
		t.Fatalf("an old used code: %v", err)
	}
}

// The migration adds grant_id to oauth_codes, nullable.
func TestOAuthCodeGrantColumn(t *testing.T) {
	t.Parallel()

	db, ctx := testDB(t), context.Background()
	var nullable string
	if err := db.pool.QueryRow(ctx, `SELECT is_nullable FROM information_schema.columns
		WHERE table_name = 'oauth_codes' AND column_name = 'grant_id'`).Scan(&nullable); err != nil || nullable != "YES" {
		t.Fatalf("oauth_codes.grant_id: nullable %q, %v", nullable, err)
	}
}

func TestDeleteExpiredSignIns(t *testing.T) {
	t.Parallel()

	db, ctx := testDB(t), context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	past := now.Add(-time.Minute)
	db.SaveSignIn(ctx, auth.SavedSession{ID: "old", User: auth.User{ID: 1}, Token: []byte{1}, Created: past, Expires: past, Identity: ghIdentity(1, "octo")}, 10)
	db.SaveSignIn(ctx, auth.SavedSession{ID: "new", User: auth.User{ID: 1}, Token: []byte{1}, Created: now, Expires: now.Add(time.Hour), Identity: ghIdentity(1, "octo")}, 10)
	db.KeepCLICode(ctx, CLICode{ID: "c", Tokens: []byte("t"), Expires: past}, 10, past.Add(-time.Hour))
	db.StartDevice(ctx, DeviceCode{ID: "waiting", UserCode: "AAAA", Asked: past, Expires: past}, 10, past.Add(-time.Hour))
	db.StartDevice(ctx, DeviceCode{ID: "approved", UserCode: "BBBB", Asked: past, Expires: now.Add(time.Second)}, 10, past)
	db.ApproveDevice(ctx, "approved", []byte("k"), now)
	db.AddDeviceCount(ctx, "ask", "a", 10, 0, past.Add(-time.Hour), past)
	db.UpdatePasswordTries(ctx, "a", 0, func(tr *PasswordTries) bool { tr.Times, tr.Blocked = []time.Time{past}, past; return true })
	ended, err := db.DeleteExpiredSignIns(ctx, SignInSweep{Now: now.Add(2 * time.Second), TriesBefore: now, CountsBefore: now, NewKeysBefore: now, NoticesBefore: now})
	if err != nil {
		t.Fatal(err)
	}
	// The mergepace login code and the approved device code had keys
	// nobody collected; the waiting device code had none.
	if len(ended) != 2 {
		t.Fatalf("ended %+v", ended)
	}
	for _, e := range ended {
		if (e.Device && e.ID != "approved") || (!e.Device && e.ID != "c") {
			t.Fatalf("ended %+v", e)
		}
	}
	if _, ok, _ := db.LoadSignIn(ctx, "new", now); !ok {
		t.Fatal("a live session was swept")
	}
	if n, _ := db.DeviceCount(ctx, "ask", "a", past.Add(-time.Hour)); n != 0 {
		t.Fatal("old counts kept")
	}
	db.UpdatePasswordTries(ctx, "a", 0, func(tr *PasswordTries) bool {
		if len(tr.Times) != 0 {
			t.Fatal("old tries kept")
		}
		return false
	})
}

// The addresses counted are bounded in the database too (#1258): past the
// limit a new address is refused, writing nothing, while known addresses
// go on counting; once old counts age out, there is room again.
func TestSignInAddressesBounded(t *testing.T) {
	t.Parallel()

	db, ctx := testDB(t), context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	wrong := func(tr *PasswordTries) bool { tr.Times = append(tr.Times, now); return true }
	for _, a := range []string{"a", "b"} {
		if err := db.UpdatePasswordTries(ctx, a, 2, wrong); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpdatePasswordTries(ctx, "c", 2, wrong); !errors.Is(err, ErrFull) {
		t.Fatalf("a third address over a limit of 2: %v, want ErrFull", err)
	}
	if err := db.UpdatePasswordTries(ctx, "c", 2, func(*PasswordTries) bool { return false }); err != nil {
		t.Fatalf("a right password from a new address writes nothing, so isn't refused: %v", err)
	}
	if err := db.UpdatePasswordTries(ctx, "a", 2, wrong); err != nil {
		t.Fatalf("a known address over the limit: %v", err)
	}
	var n int
	db.pool.QueryRow(ctx, `SELECT count(*) FROM password_tries`).Scan(&n)
	if n != 2 {
		t.Fatalf("%d addresses kept, want 2", n)
	}

	since := now.Add(-time.Minute)
	for _, a := range []string{"a", "b"} {
		if ok, err := db.AddDeviceCount(ctx, "ask", a, 5, 2, since, now); !ok || err != nil {
			t.Fatalf("%s: %v %v", a, ok, err)
		}
	}
	if ok, err := db.AddDeviceCount(ctx, "ask", "c", 5, 2, since, now); ok || err != nil {
		t.Fatalf("a third address over a limit of 2: %v %v, want refused", ok, err)
	}
	if ok, _ := db.AddDeviceCount(ctx, "ask", "a", 5, 2, since, now); !ok {
		t.Fatal("a known address over the limit was refused")
	}
	if ok, _ := db.AddDeviceCount(ctx, "try", "c", 5, 2, since, now); !ok {
		t.Fatal("tries are counted apart from asks")
	}
	if ok, _ := db.AddDeviceCount(ctx, "ask", "c", 5, 2, now, now.Add(time.Second)); !ok {
		t.Fatal("once the old counts are out of the window, a new address fits")
	}
}

// The addresses are counted once every few seconds, not for every new
// address: in between the count kept is used (and only grows, so it
// refuses sooner, never later), and a window moved on further counts
// again (#1320).
func TestDeviceAddrsCountKept(t *testing.T) {
	t.Parallel()

	db, ctx := testDB(t), context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	since := now.Add(-time.Minute)
	for _, a := range []string{"a", "b"} {
		if ok, err := db.AddDeviceCount(ctx, "ask", a, 5, 2, since, now); !ok || err != nil {
			t.Fatalf("%s: %v %v", a, ok, err)
		}
	}
	// Another copy's counts go away: this copy's kept count still says 2.
	if _, err := db.pool.Exec(ctx, `DELETE FROM device_counts`); err != nil {
		t.Fatal(err)
	}
	if ok, _ := db.AddDeviceCount(ctx, "ask", "c", 5, 2, since.Add(time.Second), now.Add(time.Second)); ok {
		t.Fatal("the kept count wasn't used")
	}
	if ok, _ := db.AddDeviceCount(ctx, "ask", "c", 5, 2, since.Add(deviceAddrsFor+time.Second), now.Add(deviceAddrsFor+time.Second)); !ok {
		t.Fatal("past deviceAddrsFor the addresses weren't counted again")
	}
}

// Copies keeping codes at once can't pass the limit: the count and the
// insert hold one lock (#1258).
func TestCodesLimitInParallel(t *testing.T) {
	t.Parallel()

	db, ctx := testDB(t), context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	const tries, max = 12, 5
	var wg sync.WaitGroup
	var mu sync.Mutex
	kept, started := 0, 0
	for i := range tries {
		wg.Add(2)
		go func() {
			defer wg.Done()
			err := db.KeepCLICode(ctx, CLICode{ID: fmt.Sprint("c", i), Tokens: []byte("t"), Expires: now.Add(time.Minute)}, max, now)
			if err != nil && !errors.Is(err, ErrFull) {
				t.Error(err)
			}
			mu.Lock()
			if err == nil {
				kept++
			}
			mu.Unlock()
		}()
		go func() {
			defer wg.Done()
			taken, err := db.StartDevice(ctx, DeviceCode{ID: fmt.Sprint("d", i), UserCode: fmt.Sprint("U", i), Asked: now, Expires: now.Add(time.Minute), Interval: time.Second}, max, now)
			if err != nil && !errors.Is(err, ErrFull) {
				t.Error(err)
			}
			mu.Lock()
			if err == nil && !taken {
				started++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if kept != max || started != max {
		t.Fatalf("kept %d login codes and %d device codes, want %d each", kept, started, max)
	}
}

// #4127: setup codes are counted per owner and for everyone under one
// lock, found by their hash or their request's, written back under a row
// lock, and swept once ended, handing back keys nobody took.
func TestSetupCodes(t *testing.T) {
	t.Parallel()

	db, ctx := testDB(t), context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	keep := func(id, owner string, expires time.Time) (bool, error) {
		return db.KeepSetupCode(ctx, SetupCode{ID: id, Code: []byte("sealed " + id), Owner: owner, Choice: []byte(`{"Slots":2}`),
			Made: now, Expires: expires, State: "waiting"}, 2, 3, now)
	}
	for _, id := range []string{"a1", "a2"} {
		if taken, err := keep(id, "ann", now.Add(time.Minute)); err != nil || taken {
			t.Fatalf("keep %s: %v %v", id, taken, err)
		}
	}
	if _, err := keep("a3", "ann", now.Add(time.Minute)); !errors.Is(err, ErrFull) {
		t.Fatalf("over the owner's limit: %v", err)
	}
	if taken, err := keep("a1", "bob", now.Add(time.Minute)); err != nil || !taken {
		t.Fatalf("a code in use: %v %v", taken, err)
	}
	if _, err := keep("b1", "bob", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := keep("b2", "bob", now.Add(time.Minute)); !errors.Is(err, ErrFull) {
		t.Fatalf("over everyone's limit: %v", err)
	}
	mine, err := db.SetupCodes(ctx, "ann", now)
	if err != nil || len(mine) != 2 || string(mine[0].Choice) != `{"Slots": 2}` || string(mine[1].Code) != "sealed "+mine[1].ID {
		t.Fatalf("ann's codes: %v %+v", err, mine)
	}

	found, err := db.UpdateSetupCode(ctx, "a1", now, func(c *SetupCode) bool {
		c.State, c.Request, c.Machine, c.From, c.Used, c.Tokens = "approved", "r1", "box", "192.0.2.1", now, []byte("keys")
		return true
	})
	if err != nil || !found {
		t.Fatalf("update: %v %v", found, err)
	}
	var got SetupCode
	if found, _ := db.UpdateSetupRequest(ctx, "r1", now, func(c *SetupCode) bool { got = *c; return false }); !found ||
		got.ID != "a1" || got.Machine != "box" || !got.Used.Equal(now) || string(got.Tokens) != "keys" {
		t.Fatalf("by request: %v %+v", found, got)
	}
	if found, _ := db.UpdateSetupCode(ctx, "a1", now.Add(time.Minute), func(*SetupCode) bool { return true }); found {
		t.Fatal("an ended code found")
	}

	ended, err := db.DeleteExpiredSignIns(ctx, SignInSweep{Now: now.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	var setup []string
	for _, e := range ended {
		if e.Setup && !e.Device {
			setup = append(setup, e.ID+"="+string(e.Tokens))
		}
	}
	if len(setup) != 1 || setup[0] != "a1=keys" {
		t.Fatalf("swept setup codes with keys: %v", setup)
	}
	if left, _ := db.SetupCodes(ctx, "ann", now); len(left) != 0 {
		t.Fatalf("ended codes kept: %+v", left)
	}
}
