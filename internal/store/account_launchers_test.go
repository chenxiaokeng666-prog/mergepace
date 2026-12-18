package store

import (
	"context"
	"slices"
	"testing"

	"github.com/mergepace/mergepace/internal/launcher"
)

// Launchers are found by who added them, by account ID (#1929): alice
// (account 1) added one, renamed her login to alice2, and bob (account 2)
// took "alice" and added one. Deleting either account deletes only that
// person's. A launcher saved before IDs were kept (created_by_id 0) goes
// only when the caller says the login is still the person's, and is
// listed by OldAccountLaunchers until then.
func TestDeleteAccountLaunchersByID(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	ids := map[string]string{"l-alice": "l-aaaaaaaaaaa1", "l-bob": "l-aaaaaaaaaaa2", "l-old": "l-aaaaaaaaaaa3"}
	name := map[string]string{}
	for k, v := range ids {
		name[v] = k
	}
	add := func(id, by string, byID int64) {
		t.Helper()
		// Through AddLauncher, as Setup and the CI offer save them.
		l := testLauncher(t, ids[id], "acme/app")
		l.CreatedBy, l.CreatedByID = by, byID
		if err := db.AddLauncher(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	add("l-alice", "alice", 1)
	add("l-bob", "alice", 2)
	add("l-old", "alice", 0) // whose? alice's then, or bob's since

	left := func() []string {
		t.Helper()
		list, err := db.RepoLaunchers(ctx, "acme/app")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, l := range list {
			got = append(got, name[l.ID])
		}
		slices.Sort(got)
		return got
	}

	// The ID is saved and read back.
	if list, err := db.RepoLaunchers(ctx, "acme/app"); err != nil || len(list) != 3 {
		t.Fatalf("launchers: %d %v", len(list), err)
	} else {
		for _, l := range list {
			if want := map[string]int64{"l-alice": 1, "l-bob": 2, "l-old": 0}[name[l.ID]]; l.CreatedByID != want {
				t.Errorf("%s: created_by_id %d, want %d", name[l.ID], l.CreatedByID, want)
			}
		}
	}

	// bob is deleted while GitHub says "alice" isn't his (or can't say):
	// only his launcher goes; the old one is listed, not deleted.
	bob := Account{ID: 2, Login: "alice"}
	old, total, err := db.OldAccountLaunchers(ctx, bob)
	if err != nil || len(old) != 1 || total != 1 || name[old[0].ID] != "l-old" || old[0].Sealed != nil {
		t.Fatalf("old launchers: %+v %d %v", old, total, err)
	}
	gone, err := db.DeleteAccountLaunchers(ctx, bob, false)
	if err != nil || len(gone) != 1 || name[gone[0].ID] != "l-bob" {
		t.Fatalf("bob's launchers: %+v %v", gone, err)
	}
	if got := left(); !slices.Equal(got, []string{"l-alice", "l-old"}) {
		t.Errorf("left after bob: %v", got)
	}

	// alice, now alice2, is deleted: her launcher goes, though it was
	// added under "alice"; nothing is saved by login alice2.
	alice := Account{ID: 1, Login: "alice2"}
	if old, total, err := db.OldAccountLaunchers(ctx, alice); err != nil || len(old) != 0 || total != 0 {
		t.Errorf("alice2's old launchers: %+v %d %v", old, total, err)
	}
	gone, err = db.DeleteAccountLaunchers(ctx, alice, true)
	if err != nil || len(gone) != 1 || name[gone[0].ID] != "l-alice" {
		t.Fatalf("alice's launchers: %+v %v", gone, err)
	}
	if got := left(); !slices.Equal(got, []string{"l-old"}) {
		t.Errorf("left after alice: %v", got)
	}

	// Someone whose login GitHub says is theirs: the old row goes.
	gone, err = db.DeleteAccountLaunchers(ctx, Account{ID: 3, Login: "Alice"}, true)
	if err != nil || len(gone) != 1 || name[gone[0].ID] != "l-old" {
		t.Fatalf("old launcher, login theirs: %+v %v", gone, err)
	}
	if got := left(); len(got) != 0 {
		t.Errorf("left: %v", got)
	}
}

// A cut list of launchers saved by login still says how many there are
// in all (#1978), so the account page can say "and N more".
func TestOldAccountLaunchersCount(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	for _, id := range []string{"l-aaaaaaaaaab1", "l-aaaaaaaaaab2", "l-aaaaaaaaaab3"} {
		l := testLauncher(t, id, "acme/app")
		l.CreatedBy = "alice"
		if err := db.AddLauncher(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	a := Account{ID: 2, Login: "Alice"}
	for limit, want := range map[int]int{1: 1, 2: 2, 3: 3, 5: 3} {
		list, total, err := db.oldAccountLaunchers(ctx, a, limit)
		if err != nil || len(list) != want || total != 3 {
			t.Errorf("limit %d: %d listed, %d in all, %v; want %d, 3", limit, len(list), total, err, want)
		}
	}
}

// AccountRepoLaunchers lists everyone's launchers in each repository where
// the person has one that deleting their account removes, by account ID,
// and by login only when the login is theirs; a cut list says so (#4944).
func TestAccountRepoLaunchers(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	add := func(id, repo, by string, byID int64) {
		t.Helper()
		l := testLauncher(t, id, repo)
		l.CreatedBy, l.CreatedByID = by, byID
		if err := db.AddLauncher(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	add("l-aaaaaaaaaac1", "acme/app", "alice", 1)
	add("l-aaaaaaaaaac2", "acme/app", "bob", 2)
	add("l-aaaaaaaaaac3", "acme/other", "bob", 2)
	add("l-aaaaaaaaaac4", "acme/old", "alice", 0)
	alice := Account{ID: 1, Login: "Alice"}
	ids := func(list []launcher.Launcher) []string {
		var out []string
		for _, l := range list {
			if l.Sealed != nil {
				t.Errorf("%s: secret returned", l.ID)
			}
			out = append(out, l.ID)
		}
		slices.Sort(out)
		return out
	}
	for theirs, want := range map[bool][]string{
		false: {"l-aaaaaaaaaac1", "l-aaaaaaaaaac2"},
		true:  {"l-aaaaaaaaaac1", "l-aaaaaaaaaac2", "l-aaaaaaaaaac4"},
	} {
		list, cut, err := db.AccountRepoLaunchers(ctx, alice, theirs)
		if err != nil || cut || !slices.Equal(ids(list), want) {
			t.Errorf("login theirs %v: %v cut %v, %v; want %v", theirs, ids(list), cut, err, want)
		}
	}
	if list, cut, err := db.accountRepoLaunchers(ctx, alice, false, 1); err != nil || !cut || len(list) != 1 {
		t.Errorf("cut list: %d cut %v, %v", len(list), cut, err)
	}
	if _, _, err := db.AccountRepoLaunchers(ctx, Account{}, false); err == nil {
		t.Error("no account: no error")
	}
}
