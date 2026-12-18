package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/settings"
)

// Rows saved before IDs were kept (the migration's starting point) get
// their IDs from the code host, and from then on are only used for that
// repository: a new repository at the same name inherits nothing.
func TestFillRepoIDsMigratesOldRows(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	// Old rows: no IDs anywhere.
	if err := db.SaveSettings(ctx, []settings.Settings{repoSettings("acme/app", 7, now), repoSettings("acme/gone", 3, now)}); err != nil {
		t.Fatal(err)
	}
	for _, l := range []launcher.Launcher{testLauncher(t, "l-1", "acme/app"), testLauncher(t, "l-2", "Acme/App"), testLauncher(t, "l-3", "acme/gone")} {
		if err := db.SaveLauncher(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	signer, _ := agenttoken.NewSigner(tokenKey)
	reg := &agenttoken.Registry{}
	tok, c, _ := signer.Make("acme/app", "octo", now)
	wtok, w, _ := signer.MakeWorker([]string{"acme/gone", "ACME/app"}, agenttoken.RoleBuilder, "octo", 1, now)
	reg.Add(c, now)
	reg.Add(w, now)
	if err := db.SaveTokens(ctx, reg.All(now), now); err != nil {
		t.Fatal(err)
	}

	// The code host is down: nothing is filled in.
	down := errors.New("connection refused")
	if _, err := db.FillRepoIDs(ctx, "github.com", func(context.Context, string) (string, error) { return "", down }); !errors.Is(err, down) {
		t.Fatalf("code host down: %v", err)
	}

	res, err := db.FillRepoIDs(ctx, "github.com", codeHost(map[string]string{"acme/app": "42"}))
	if err != nil {
		t.Fatal(err)
	}
	// acme/app: settings, 2 launchers, 2 tokens; acme/gone, marked gone:
	// settings, a launcher and the worker key.
	if res.Names != 2 || res.Missing != 1 || res.Rows != 5 || res.Gone != 3 {
		t.Fatalf("FillRepoIDs: %+v, want 2 names, 1 missing, 5 rows, 3 gone", res)
	}
	// Running it again changes nothing more.
	if res, err := db.FillRepoIDs(ctx, "github.com", codeHost(map[string]string{"acme/app": "43"})); err != nil || res.Rows != 0 {
		t.Fatalf("second run: %+v, %v", res, err)
	}

	sets, _, err := db.LoadSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st := &settings.Store{Base: config.Default()}
	st.Restore(sets)
	if got, err := st.Checked("acme/app", "github.com", "42"); err != nil || got.MaxAgents != 7 {
		t.Fatalf("settings after the migration: %+v, %v", got, err)
	}
	if got, err := st.Checked("acme/app", "github.com", "99"); !errors.Is(err, settings.ErrReplaced) || got.MaxAgents == 7 {
		t.Fatalf("new repository at the name: %+v, %v", got, err)
	}
	if got, err := st.Checked("acme/gone", "github.com", "5"); !errors.Is(err, settings.ErrReplaced) || got.MaxAgents == 3 {
		t.Fatalf("settings of a repository the code host didn't have: %+v, %v", got, err)
	}

	ls, err := db.LoadLaunchers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range ls {
		want := error(nil)
		if l.ID == "l-3" {
			want = launcher.ErrOtherRepo
		}
		if err := l.UsableFor("acme/app", "github.com", "42"); !errors.Is(err, want) {
			t.Errorf("launcher %s: %v, want %v", l.ID, err, want)
		}
		if l.ID != "l-3" {
			if err := l.UsableFor("acme/app", "github.com", "99"); !errors.Is(err, launcher.ErrReplaced) {
				t.Errorf("launcher %s for a new repository: %v", l.ID, err)
			}
		}
	}
	byID, err := db.RepoLaunchersByID(ctx, "github.com", "42")
	if err != nil || len(byID) != 2 {
		t.Fatalf("RepoLaunchersByID: %d, %v; want 2", len(byID), err)
	}
	if _, err := db.RepoLaunchersByID(ctx, "github.com", ""); !errors.Is(err, launcher.ErrRepoIDUnknown) {
		t.Fatalf("RepoLaunchersByID without an ID: %v", err)
	}

	saved, err := db.LoadTokens(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	after := &agenttoken.Registry{}
	after.WaitForSaved()
	after.Restore(saved)
	if _, err := after.CheckFor(signer, tok, "acme/app", "github.com", "42", now); err != nil {
		t.Fatalf("old token after the migration: %v", err)
	}
	if _, err := after.CheckFor(signer, tok, "acme/app", "github.com", "99", now); !errors.Is(err, agenttoken.ErrReplaced) {
		t.Fatalf("old token, new repository at the name: %v", err)
	}
	if _, err := after.CheckFor(signer, wtok, "acme/app", "github.com", "42", now); err != nil {
		t.Fatalf("old worker key after the migration: %v", err)
	}
	if _, err := after.CheckFor(signer, wtok, "acme/gone", "github.com", "5", now); !errors.Is(err, agenttoken.ErrReplaced) {
		t.Fatalf("old worker key, repository the code host didn't have: %v", err)
	}
	for _, s := range saved {
		if s.Kind == agenttoken.KindWorker && (len(s.RepoIDs) != 2 || s.RepoIDs[0] != agenttoken.RepoIDGone || s.RepoIDs[1] != "42") {
			t.Fatalf("worker key's IDs: %q", s.RepoIDs)
		}
	}

	// Someone else later takes the gone name and installs the app (GitHub
	// answers as it would for the old repository): the old rows stay
	// unusable, for the new repository too.
	if res, err := db.FillRepoIDs(ctx, "github.com", codeHost(map[string]string{"acme/gone": "5"})); err != nil || res.Names != 0 || res.Rows != 0 {
		t.Fatalf("later run: %+v, %v; want nothing looked up or filled in", res, err)
	}
	sets, _, _ = db.LoadSettings(ctx)
	st = &settings.Store{Base: config.Default()}
	st.Restore(sets)
	if got, err := st.Checked("acme/gone", "github.com", "5"); !errors.Is(err, settings.ErrReplaced) || got.MaxAgents == 3 {
		t.Fatalf("settings after the name was taken: %+v, %v", got, err)
	}
	// Saving the settings again from a copy without the IDs keeps them.
	if err := db.SaveSettings(ctx, []settings.Settings{repoSettings("acme/app", 8, now), repoSettings("acme/gone", 4, now)}); err != nil {
		t.Fatal(err)
	}
	if res, err := db.FillRepoIDs(ctx, "github.com", codeHost(map[string]string{"acme/app": "43", "acme/gone": "5"})); err != nil || res.Names != 0 {
		t.Fatalf("run after a save without IDs: %+v, %v; want nothing looked up", res, err)
	}
	sets, _, _ = db.LoadSettings(ctx)
	st = &settings.Store{Base: config.Default()}
	st.Restore(sets)
	if got, err := st.Checked("acme/app", "github.com", "42"); err != nil || got.MaxAgents != 8 {
		t.Fatalf("settings saved without the ID: %+v, %v; want the recorded ID kept", got, err)
	}
	if _, err := st.Checked("acme/gone", "github.com", "5"); !errors.Is(err, settings.ErrReplaced) {
		t.Fatalf("gone settings saved without the ID: %v", err)
	}
	if ls, err := db.RepoLaunchersByID(ctx, "github.com", "5"); err != nil || len(ls) != 0 {
		t.Fatalf("launchers of the new repository at the gone name: %d, %v; want none", len(ls), err)
	}
	saved, _ = db.LoadTokens(ctx, now)
	after = &agenttoken.Registry{}
	after.WaitForSaved()
	after.Restore(saved)
	if _, err := after.CheckFor(signer, wtok, "acme/gone", "github.com", "5", now); !errors.Is(err, agenttoken.ErrReplaced) {
		t.Fatalf("old worker key after the name was taken: %v", err)
	}
}

// The gone marker is one value everywhere.
func TestRepoIDGoneIsShared(t *testing.T) {
	t.Parallel()

	if launcher.RepoIDGone != settings.RepoIDGone || agenttoken.RepoIDGone != settings.RepoIDGone {
		t.Fatal("RepoIDGone differs between packages")
	}
}

// A rename or transfer keeps settings, launchers and access keys, under the
// new name.
func TestRenameRepoKeepsEverything(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	st := repoSettings("acme/app", 7, now)
	st.Host, st.RepoID = "github.com", "42"
	// Settings left under the new name by another repository that had it.
	stale := repoSettings("neworg/app", 2, now)
	stale.Host, stale.RepoID = "github.com", "77"
	if err := db.SaveSettings(ctx, []settings.Settings{st, stale}); err != nil {
		t.Fatal(err)
	}
	l := testLauncher(t, "l-1", "acme/app")
	l.Host, l.RepoID = "github.com", "42"
	if err := db.SaveLauncher(ctx, l); err != nil {
		t.Fatal(err)
	}
	signer, _ := agenttoken.NewSigner(tokenKey)
	app := agenttoken.Repo{Name: "acme/app", Host: "github.com", ID: "42"}
	tok, c, _ := signer.MakeFor(app, "octo", 1, false, now)
	wtok, w, _ := signer.MakeWorkerFor([]agenttoken.Repo{{Name: "acme/web", Host: "github.com", ID: "9"}, app}, agenttoken.RoleBuilder, "octo", 1, now)
	reg := &agenttoken.Registry{}
	reg.Add(c, now)
	reg.Add(w, now)
	if err := db.SaveTokens(ctx, reg.All(now), now); err != nil {
		t.Fatal(err)
	}

	n, err := db.RenameRepo(ctx, "github.com", "42", "neworg/app")
	if err != nil {
		t.Fatal(err)
	}
	if n != 5 { // stale settings removed, settings, launcher, token, worker key
		t.Fatalf("RenameRepo changed %d rows, want 5", n)
	}
	if n, err := db.RenameRepo(ctx, "github.com", "42", "neworg/app"); err != nil || n != 0 {
		t.Fatalf("second rename: %d, %v", n, err)
	}

	sets, _, err := db.LoadSettings(ctx)
	if err != nil || len(sets) != 1 || sets[0].Repo != "neworg/app" || sets[0].MaxAgents != 7 || sets[0].RepoID != "42" {
		t.Fatalf("settings after the rename: %+v, %v", sets, err)
	}
	ls, err := db.RepoLaunchers(ctx, "neworg/app")
	if err != nil || len(ls) != 1 || ls[0].UsableFor("neworg/app", "github.com", "42") != nil {
		t.Fatalf("launchers after the rename: %+v, %v", ls, err)
	}
	// A launcher can't be saved over to another repository's ID.
	moved := ls[0]
	moved.RepoID = "43"
	if err := db.SaveLauncher(ctx, moved); err == nil {
		t.Fatal("a launcher was moved to another repository ID")
	}
	saved, err := db.LoadTokens(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range saved {
		if s.Kind == agenttoken.KindWorker && (s.Repos[0] != "acme/web" || s.Repos[1] != "neworg/app") {
			t.Fatalf("worker key's repositories: %q", s.Repos)
		}
		if s.Kind == "" && s.Repo != "neworg/app" {
			t.Fatalf("token's repository: %q", s.Repo)
		}
	}
	after := &agenttoken.Registry{}
	after.WaitForSaved()
	after.Restore(saved)
	for _, k := range []string{tok, wtok} {
		if _, err := after.CheckFor(signer, k, "neworg/app", "github.com", "42", now); err != nil {
			t.Fatalf("token after the rename: %v", err)
		}
	}
	if _, err := db.RenameRepo(ctx, "github.com", "", "x/y"); err == nil {
		t.Fatal("rename without an ID")
	}
	if _, err := db.RenameRepo(ctx, "github.com", "42", "no-slash"); err == nil {
		t.Fatal("rename to a bad name")
	}
}

// An ID once recorded on a token stays: a copy without it (or with
// another) doesn't change it.
func TestSaveTokensKeepsRecordedIDs(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	tok := agenttoken.Issued{Nonce: "n1", Repo: "acme/app", Issued: now, Expires: now.Add(time.Hour), Host: "github.com", RepoID: "42"}
	if err := db.SaveTokens(ctx, []agenttoken.Issued{tok}, now); err != nil {
		t.Fatal(err)
	}
	tok.Host, tok.RepoID = "", ""
	if err := db.SaveTokens(ctx, []agenttoken.Issued{tok}, now); err != nil {
		t.Fatal(err)
	}
	tok.Host, tok.RepoID = "github.com", "43"
	if err := db.SaveTokens(ctx, []agenttoken.Issued{tok}, now); err != nil {
		t.Fatal(err)
	}
	saved, err := db.LoadTokens(ctx, now)
	if err != nil || len(saved) != 1 || saved[0].RepoID != "42" || saved[0].Host != "github.com" {
		t.Fatalf("saved: %+v, %v", saved, err)
	}
	// Filled in later on a token saved without one.
	old := agenttoken.Issued{Nonce: "n2", Repo: "acme/app", Issued: now, Expires: now.Add(time.Hour)}
	db.SaveTokens(ctx, []agenttoken.Issued{old}, now)
	old.Host, old.RepoID = "github.com", "42"
	db.SaveTokens(ctx, []agenttoken.Issued{old}, now)
	w := agenttoken.Issued{Nonce: "w", Kind: agenttoken.KindWorker, Role: "builder", Repos: []string{"a/b", "c/d"}, Issued: now, Expires: now.Add(time.Hour)}
	db.SaveTokens(ctx, []agenttoken.Issued{w}, now)
	w.Host, w.RepoIDs = "github.com", []string{"", "8"}
	db.SaveTokens(ctx, []agenttoken.Issued{w}, now)
	w.RepoIDs = []string{"1", "9"} // the 8 stays
	db.SaveTokens(ctx, []agenttoken.Issued{w}, now)
	saved, _ = db.LoadTokens(ctx, now)
	for _, s := range saved {
		switch s.Nonce {
		case "n2":
			if s.RepoID != "42" {
				t.Fatalf("filled-in ID not saved: %+v", s)
			}
		case "w":
			if len(s.RepoIDs) != 2 || s.RepoIDs[0] != "" || s.RepoIDs[1] != "8" {
				t.Fatalf("worker key's IDs: %q", s.RepoIDs)
			}
		}
	}
}

// Two names with one ID (an older copy's settings) are saved with the ID
// on one only.
func TestSaveSettingsOneRowPerID(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	a, b := repoSettings("acme/a", 2, now), repoSettings("acme/b", 3, now)
	a.Host, a.RepoID, b.Host, b.RepoID = "github.com", "1", "github.com", "1"
	if err := db.SaveSettings(ctx, []settings.Settings{a, b}); err != nil {
		t.Fatal(err)
	}
	got, _, err := db.LoadSettings(ctx)
	if err != nil || len(got) != 2 || got[0].RepoID != "1" || got[1].RepoID != settings.RepoIDGone {
		t.Fatalf("loaded: %+v, %v; want the second marked gone", got, err)
	}
}

// A rename onto a name that holds rows of other repositories: rows with
// another ID stay theirs, rows without an ID are marked gone, so neither
// the renamed repository nor a later fill gets them.
func TestRenameRepoOntoAnOccupiedName(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	mine := testLauncher(t, "l-1", "acme/app")
	mine.Host, mine.RepoID = "github.com", "42"
	other := testLauncher(t, "l-2", "neworg/app")
	other.Host, other.RepoID = "github.com", "77"
	unbound := testLauncher(t, "l-3", "neworg/app")
	for _, l := range []launcher.Launcher{mine, other, unbound} {
		if err := db.SaveLauncher(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	signer, _ := agenttoken.NewSigner(tokenKey)
	reg := &agenttoken.Registry{}
	oldTok, c, _ := signer.Make("neworg/app", "octo", now)
	wtok, w, _ := signer.MakeWorker([]string{"neworg/app", "acme/web"}, agenttoken.RoleBuilder, "octo", 1, now)
	reg.Add(c, now)
	reg.Add(w, now)
	if err := db.SaveTokens(ctx, reg.All(now), now); err != nil {
		t.Fatal(err)
	}

	if _, err := db.RenameRepo(ctx, "github.com", "42", "neworg/app"); err != nil {
		t.Fatal(err)
	}
	ls, err := db.RepoLaunchers(ctx, "neworg/app")
	if err != nil || len(ls) != 3 {
		t.Fatalf("launchers at the name: %d, %v", len(ls), err)
	}
	for _, l := range ls {
		want := launcher.ErrReplaced
		switch l.ID {
		case "l-1":
			want = nil
		case "l-3":
			if l.RepoID != launcher.RepoIDGone {
				t.Fatalf("unbound launcher at the new name: ID %q, want it marked gone", l.RepoID)
			}
		}
		if err := l.UsableFor("neworg/app", "github.com", "42"); !errors.Is(err, want) {
			t.Errorf("launcher %s: %v, want %v", l.ID, err, want)
		}
	}
	// A later fill gives the renamed repository nothing more.
	if res, err := db.FillRepoIDs(ctx, "github.com", codeHost(map[string]string{"neworg/app": "42", "acme/web": "9"})); err != nil || res.Rows != 1 {
		t.Fatalf("fill after the rename: %+v, %v; want only the worker key's acme/web", res, err)
	}
	if byID, err := db.RepoLaunchersByID(ctx, "github.com", "42"); err != nil || len(byID) != 1 {
		t.Fatalf("the renamed repository's launchers: %d, %v; want 1", len(byID), err)
	}
	saved, _ := db.LoadTokens(ctx, now)
	after := &agenttoken.Registry{}
	after.WaitForSaved()
	after.Restore(saved)
	for _, k := range []string{oldTok, wtok} {
		if _, err := after.CheckFor(signer, k, "neworg/app", "github.com", "42", now); !errors.Is(err, agenttoken.ErrReplaced) {
			t.Fatalf("old token at the new name: %v, want ErrReplaced", err)
		}
	}
	if _, err := after.CheckFor(signer, wtok, "acme/web", "github.com", "9", now); err != nil {
		t.Fatalf("worker key's other repository: %v", err)
	}
}

// Two names whose settings resolve to one ID (an old name the code host
// still answers for): the most recently saved keeps it and the other is
// marked gone, so whoever later creates a repository at the old name
// inherits nothing.
func TestFillRepoIDsTwoNamesOneID(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	// acme/zeta is the old name (saved earlier), acme/alpha the current one.
	if err := db.SaveSettings(ctx, []settings.Settings{repoSettings("acme/alpha", 3, now), repoSettings("acme/zeta", 9, now.Add(-time.Hour))}); err != nil {
		t.Fatal(err)
	}
	if res, err := db.FillRepoIDs(ctx, "github.com", codeHost(map[string]string{"acme/alpha": "5", "acme/zeta": "5"})); err != nil || res.Rows != 1 || res.Gone != 1 {
		t.Fatalf("fill: %+v, %v; want one row filled in and one gone", res, err)
	}
	// Someone creates acme/zeta: nothing is looked up again.
	if res, err := db.FillRepoIDs(ctx, "github.com", codeHost(map[string]string{"acme/zeta": "9"})); err != nil || res.Names != 0 {
		t.Fatalf("later run: %+v, %v; want nothing looked up", res, err)
	}
	sets, _, _ := db.LoadSettings(ctx)
	st := &settings.Store{Base: config.Default()}
	st.Restore(sets)
	if got, err := st.Checked("acme/alpha", "github.com", "5"); err != nil || got.MaxAgents != 3 {
		t.Fatalf("current name: %+v, %v; want its own settings", got, err)
	}
	if got, err := st.Checked("acme/zeta", "github.com", "9"); !errors.Is(err, settings.ErrReplaced) || got.MaxAgents == 9 {
		t.Fatalf("new repository at the old name: %+v, %v; want ErrReplaced and the defaults", got, err)
	}
}
