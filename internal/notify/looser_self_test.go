package notify

import (
	"context"
	"testing"
	"time"
)

// A looser change made by the repository's only admin isn't put to that
// admin again; with a second admin, the other one is still asked.
func TestLooserNotPutToItsOnlyAdmin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	at := t0.Add(time.Minute)
	seen := t0.Add(-time.Hour)
	d, ok := SettingsLooser("acme/app", "octo", "Agent starts a day", "Agent starts a day: 1 → 2", at, Links{})
	if !ok {
		t.Fatal("no draft")
	}
	solo := NewMemory()
	for _, v := range []Viewer{
		{Person: 1, Login: "octo", Repo: "acme/app", Access: "admin", Seen: seen},
		{Person: 2, Login: "dev", Repo: "acme/app", Access: "write", Seen: seen},
	} {
		if err := solo.SeeRepo(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := Deliver(ctx, solo, d, Recipients{}, at); err != nil || n != 0 {
		t.Errorf("only admin was asked about their own change: %d (%v)", n, err)
	}

	two := NewMemory()
	for _, v := range []Viewer{
		{Person: 1, Login: "octo", Repo: "acme/app", Access: "admin", Seen: seen},
		{Person: 3, Login: "Boss", Repo: "acme/app", Access: "admin", Seen: seen},
	} {
		if err := two.SeeRepo(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := Deliver(ctx, two, d, Recipients{}, at); err != nil || n != 2 {
		t.Errorf("with two admins delivered %d (%v), want 2", n, err)
	}
	// Another admin's change is put to the only admin.
	other, _ := SettingsLooser("acme/app", "someone-else", "Agent starts a day", "x: 1 → 2", at, Links{})
	if n, _ := Deliver(ctx, solo, other, Recipients{}, at); n != 1 {
		t.Errorf("a change by another person delivered %d, want 1", n)
	}
}
