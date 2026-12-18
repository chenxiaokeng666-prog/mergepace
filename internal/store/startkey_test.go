package store

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

func TestStartKeyStates(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	for _, id := range []string{"s-00000000a1", "s-00000000a2", "s-00000000a3"} {
		if err := db.AddStart(ctx, launcher.Start{ID: id, Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", At: now, Result: launcher.ResultPending}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AddStart(ctx, launcher.Start{ID: "s-00000000a4", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", At: now, Result: launcher.ResultPending}); err != nil {
		t.Fatal(err)
	}
	// a1: never asked for; a2: asked for, no key; a3: asked for, key given;
	// a4: key given, then asked for again (#3202).
	for _, id := range []string{"s-00000000a2", "s-00000000a3", "s-00000000a4"} {
		if ok, err := db.BindStart(ctx, "acme/app", id, "account:7", ""); !ok || err != nil {
			t.Fatalf("bind %s: %v %v", id, ok, err)
		}
	}
	if ok, err := db.MarkStartKeyGiven(ctx, "ACME/app", "s-00000000a3"); !ok || err != nil {
		t.Fatalf("mark: %v %v", ok, err)
	}
	if ok, err := db.MarkStartKeyGiven(ctx, "acme/app", "s-00000000a4"); !ok || err != nil {
		t.Fatalf("mark a4: %v %v", ok, err)
	}
	if ok, err := db.MarkStartKeyAskedAgain(ctx, "Acme/App", "s-00000000a4"); !ok || err != nil {
		t.Fatalf("mark asked again: %v %v", ok, err)
	}
	if ok, err := db.MarkStartKeyAskedAgain(ctx, "acme/app", "s-00000000ff"); ok || err != nil {
		t.Fatalf("marked asked again for a start that doesn't exist: %v %v", ok, err)
	}
	if ok, err := db.MarkStartKeyAskedAgain(ctx, "acme/other", "s-00000000a3"); ok || err != nil {
		t.Fatalf("marked asked again for another repository's start: %v %v", ok, err)
	}
	if ok, err := db.MarkStartKeyGiven(ctx, "acme/app", "s-00000000ff"); ok || err != nil {
		t.Fatalf("marked a start that doesn't exist: %v %v", ok, err)
	}
	if ok, err := db.MarkStartKeyGiven(ctx, "acme/other", "s-00000000a1"); ok || err != nil {
		t.Fatalf("marked another repository's start: %v %v", ok, err)
	}
	got, err := db.StartKeyStates(ctx, "acme/APP", []string{"s-00000000a1", "s-00000000a2", "s-00000000a3", "s-00000000a4", "s-00000000ff", ""})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]StartKeyState{
		"s-00000000a1": {},
		"s-00000000a2": {Bound: true},
		"s-00000000a3": {Bound: true, KeyGiven: true},
		"s-00000000a4": {Bound: true, KeyGiven: true, AskedAgain: true},
	}
	if len(got) != len(want) {
		t.Fatalf("StartKeyStates = %+v, want %+v", got, want)
	}
	for id, w := range want {
		if got[id] != w {
			t.Fatalf("StartKeyStates[%s] = %+v, want %+v", id, got[id], w)
		}
	}
	if got, err := db.StartKeyStates(ctx, "acme/other", []string{"s-00000000a3"}); err != nil || len(got) != 0 {
		t.Fatalf("another repository's starts: %+v %v", got, err)
	}
	if got, err := db.StartKeyStates(ctx, "acme/app", nil); err != nil || len(got) != 0 {
		t.Fatalf("no IDs: %+v %v", got, err)
	}
}
