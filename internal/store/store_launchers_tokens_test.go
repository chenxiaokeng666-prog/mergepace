package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
)

// Two tokens are made and one is cancelled; after a restart (a new
// registry reading the database) only the other still works.
func TestAgentTokensSurviveRestart(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	signer, err := agenttoken.NewSigner("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatal(err)
	}
	reg := &agenttoken.Registry{}
	keep, kc, _ := signer.Make("acme/app", "octo", now)
	gone, gc, _ := signer.Make("acme/app", "octo", now)
	// A worker key in a setup group keeps its group (#654).
	_, wc, _ := signer.MakeWorkerInGroup([]agenttoken.Repo{{Name: "acme/app"}}, agenttoken.RoleBuilder, "octo", 42, "grp-1", now)
	reg.Add(kc, now)
	reg.Add(gc, now)
	reg.Add(wc, now)
	if _, err := reg.CancelBy(gc.Nonce, "admin", 42, now); err != nil {
		t.Fatal(err)
	}
	expired := agenttoken.Issued{Nonce: "old", Repo: "acme/app", Issued: now.Add(-agenttoken.Lifetime - time.Hour), Expires: now.Add(-time.Hour)}
	if err := db.SaveTokens(ctx, append(reg.All(now), expired), now); err != nil {
		t.Fatal(err)
	}

	after := &agenttoken.Registry{}
	after.WaitForSaved()
	saved, err := db.LoadTokens(ctx, now)
	if err != nil || len(saved) != 3 {
		t.Fatalf("loaded %d tokens (%v), want 3", len(saved), err)
	}
	after.Restore(saved)
	if got, _ := after.Get(wc.Nonce); got.Group != "grp-1" || got.SelfKey() != "grp-1" {
		t.Fatalf("restored worker key lost its setup group: %+v", got)
	}
	if _, err := after.Check(signer, keep, now); err != nil {
		t.Fatalf("kept token after restart: %v", err)
	}
	if _, err := after.Check(signer, gone, now); !errors.Is(err, agenttoken.ErrCancelled) {
		t.Fatalf("cancelled token after restart: %v", err)
	}
	if got, _ := after.Get(gc.Nonce); got.CancelledBy != "admin" || got.CancelledByID != 42 || got.By != "octo" || !got.Cancelled.Equal(now) {
		t.Fatalf("restored token: %+v", got)
	}

	// Saving an older copy where it still works doesn't undo the cancel.
	stale := saved
	for i := range stale {
		stale[i].Cancelled, stale[i].CancelledBy, stale[i].CancelledByID = time.Time{}, "", 0
	}
	if err := db.SaveTokens(ctx, stale, now); err != nil {
		t.Fatal(err)
	}
	again, _ := db.LoadTokens(ctx, now)
	cancelled := 0
	for _, tk := range again {
		if !tk.Cancelled.IsZero() {
			cancelled++
			if tk.Nonce != gc.Nonce || tk.CancelledBy != "admin" || tk.CancelledByID != 42 {
				t.Fatalf("wrong token cancelled: %+v", tk)
			}
		}
	}
	if cancelled != 1 {
		t.Fatalf("%d cancelled tokens saved, want 1", cancelled)
	}
	var n int
	db.pool.QueryRow(ctx, "SELECT count(*) FROM agent_tokens WHERE nonce = 'old'").Scan(&n)
	if n != 0 {
		t.Fatal("expired token kept")
	}
}

// A repository-owned key keeps its kind and the earliest loss of admin
// across saves; admin seen again clears it.
func TestOwnedTokenSaved(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	signer, _ := agenttoken.NewSigner("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	_, c, _ := signer.MakeOwned("acme/app", "octo", 7, now)
	reg := &agenttoken.Registry{}
	reg.Add(c, now)
	reg.SetLostAdmin(c.Nonce, now.Add(-time.Hour))
	if err := db.SaveTokens(ctx, reg.All(now), now); err != nil {
		t.Fatal(err)
	}
	// Another copy saw it later: the earlier time stays.
	later := reg.All(now)
	later[0].LostAdmin = now
	if err := db.SaveTokens(ctx, later, now); err != nil {
		t.Fatal(err)
	}
	got, _ := db.LoadTokens(ctx, now)
	if len(got) != 1 || !got[0].Owned || !got[0].LostAdmin.Equal(now.Add(-time.Hour)) {
		t.Fatalf("loaded %+v", got)
	}
	// A save never clears it: the copy saving may hold an older record
	// (#917). Admin again clears it through Keys.SetLostAdmin.
	got[0].LostAdmin = time.Time{}
	if err := db.SaveTokens(ctx, got, now); err != nil {
		t.Fatal(err)
	}
	if again, _ := db.LoadTokens(ctx, now); len(again) != 1 || !again[0].LostAdmin.Equal(now.Add(-time.Hour)) {
		t.Fatalf("a save cleared it: %+v", again)
	}
	if at, ok, err := db.Keys().SetLostAdmin(ctx, c.Nonce, time.Time{}); err != nil || !ok || !at.IsZero() {
		t.Fatalf("cleared: %v %v %v", at, ok, err)
	}
	if again, _ := db.LoadTokens(ctx, now); len(again) != 1 || !again[0].LostAdmin.IsZero() {
		t.Fatalf("after admin again: %+v", again)
	}
}

// Worker and start keys keep their kind, role, repositories, parent and
// maker ID across a restart (#465).
func TestWorkerKeysSaved(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	signer, _ := agenttoken.NewSigner("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	wtok, w, _ := signer.MakeWorker([]string{"acme/app", "acme/web"}, agenttoken.RoleReviewer, "octo", 7, now)
	stok, st, _ := signer.MakeStart(w, "acme/web", "s-0000abcd", now)
	reg := &agenttoken.Registry{}
	reg.Add(w, now)
	reg.Add(st, now)
	if err := db.SaveTokens(ctx, reg.All(now), now); err != nil {
		t.Fatal(err)
	}
	saved, err := db.LoadTokens(ctx, now)
	if err != nil || len(saved) != 2 {
		t.Fatalf("loaded %d (%v)", len(saved), err)
	}
	after := &agenttoken.Registry{}
	after.WaitForSaved()
	after.Restore(saved)
	if _, err := after.Check(signer, wtok, now); err != nil {
		t.Fatalf("worker key after restart: %v", err)
	}
	if _, err := after.Check(signer, stok, now); err != nil {
		t.Fatalf("start key after restart: %v", err)
	}
	got, _ := after.Get(w.Nonce)
	if got.Kind != agenttoken.KindWorker || got.Role != agenttoken.RoleReviewer || len(got.Repos) != 2 || got.MakerID != 7 {
		t.Fatalf("worker key restored: %+v", got)
	}
	if s, _ := after.Get(st.Nonce); s.Kind != agenttoken.KindStart || s.Parent != w.Nonce || s.Repo != "acme/web" {
		t.Fatalf("start key restored: %+v", s)
	}
}
