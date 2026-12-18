package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/settings"
)

// A save from a list that hasn't seen a rename (RenameRepo writes only the
// database) keeps the renamed repository's settings by its ID, and the
// other settings it holds under the new name don't get that ID.
func TestSaveSettingsAfterRenameFromAnOlderList(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	mine, theirs := repoSettings("acme/app", 3, now), repoSettings("neworg/app", 7, now.Add(-time.Hour))
	if err := db.SaveSettings(ctx, []settings.Settings{mine, theirs}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.FillRepoIDs(ctx, "github.com", codeHost(map[string]string{"acme/app": "42", "neworg/app": "77"})); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RenameRepo(ctx, "github.com", "42", "neworg/app"); err != nil {
		t.Fatal(err)
	}
	// The older list: both without IDs, under the old names.
	if err := db.SaveSettings(ctx, []settings.Settings{mine, theirs}); err != nil {
		t.Fatal(err)
	}
	if res, err := db.FillRepoIDs(ctx, "github.com", codeHost(map[string]string{"acme/app": "1000", "neworg/app": "42"})); err != nil || res.Names != 0 {
		t.Fatalf("fill after the save: %+v, %v; want nothing left to look up", res, err)
	}
	sets, _, _ := db.LoadSettings(ctx)
	st := &settings.Store{Base: config.Default()}
	st.Restore(sets)
	if got, err := st.Checked("neworg/app", "github.com", "42"); err != nil || got.MaxAgents != 3 {
		t.Fatalf("renamed repository: %+v, %v; want its own settings", got, err)
	}
	if got, err := st.Checked("acme/app", "github.com", "1000"); !errors.Is(err, settings.ErrReplaced) || got.MaxAgents == 3 {
		t.Fatalf("new repository at the old name: %+v, %v; want ErrReplaced", got, err)
	}
}

// An owner the code host refuses for good (SAML, 451) is skipped and
// counted, its other names without asking, and the names after them are
// still filled in; it is looked up again on the next run. Failures of
// different owners in a row stop the run (the code host unreachable).
func TestFillRepoIDsSkipsAFailingName(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	// Newest first: three owners refused one after another (SAML), then
	// acme/x refused on its own (451), then acme/y of the same owner, and
	// acme/z, whose lookup fails this run only.
	if err := db.SaveSettings(ctx, []settings.Settings{
		repoSettings("bigco/a", 3, now),
		repoSettings("BigOrg/b", 3, now.Add(-time.Minute)),
		repoSettings("bigteam/c", 3, now.Add(-2*time.Minute)),
		repoSettings("acme/x", 3, now.Add(-3*time.Minute)),
		repoSettings("acme/y", 3, now.Add(-4*time.Minute)),
		repoSettings("acme/z", 3, now.Add(-5*time.Minute)),
	}); err != nil {
		t.Fatal(err)
	}
	refused := errors.New("403: SAML enforcement")
	var asked []string
	run := 1
	lookup := func(_ context.Context, repo string) (string, error) {
		asked = append(asked, repo)
		switch {
		case repo == "acme/y":
			return "7", nil
		case repo == "acme/z" && run > 1:
			return "8", nil
		}
		return "", refused
	}
	res, err := db.FillRepoIDs(ctx, "github.com", lookup)
	if !errors.Is(err, ErrFillSkipped) || !errors.Is(err, refused) {
		t.Fatalf("err %v, want ErrFillSkipped wrapping the lookup's", err)
	}
	if res.Skipped != 5 || res.Names != 1 || res.Rows != 1 {
		t.Fatalf("result %+v", res)
	}
	if got := strings.Join(asked, " "); got != "bigco/a bigorg/b bigteam/c acme/x acme/y acme/z" {
		t.Fatalf("asked %v; want every name asked, refused ones skipped", asked)
	}
	saved, _, err := db.LoadSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range saved {
		want := ""
		if s.Repo == "acme/y" {
			want = "7"
		}
		if s.RepoID != want {
			t.Errorf("%s: ID %q, want %q", s.Repo, s.RepoID, want)
		}
	}
	// Next run: the skipped names are asked again, and acme/z, after the
	// still-refused acme/x, gets its ID.
	asked, run = nil, 2
	if res, err := db.FillRepoIDs(ctx, "github.com", lookup); !errors.Is(err, ErrFillSkipped) || res.Skipped != 4 || res.Rows != 1 ||
		strings.Join(asked, " ") != "bigco/a bigorg/b bigteam/c acme/x acme/z" {
		t.Fatalf("next run asked %v (%+v, err %v), want the five skipped names and acme/z filled", asked, res, err)
	}

	// The code host unreachable: every name is asked once and skipped;
	// the run isn't stopped by failures (the caller spaces lookups out and
	// bounds the run).
	db = testDB(t)
	var more []settings.Settings
	for i := 0; i < 5; i++ {
		more = append(more, repoSettings(fmt.Sprintf("owner-%d/app", i), 3, now))
	}
	if err := db.SaveSettings(ctx, more); err != nil {
		t.Fatal(err)
	}
	down := errors.New("connection refused")
	n := 0
	res, err = db.FillRepoIDs(ctx, "github.com", func(context.Context, string) (string, error) { n++; return "", down })
	if !errors.Is(err, ErrFillSkipped) || !errors.Is(err, down) || n != 5 || res.Skipped != 5 {
		t.Errorf("unreachable: %d lookups, %+v, err %v; want all 5 asked and skipped", n, res, err)
	}
	// An ended context stops the run at once.
	cctx, cancel := context.WithCancel(ctx)
	n = 0
	_, err = db.FillRepoIDs(cctx, "github.com", func(context.Context, string) (string, error) { n++; cancel(); return "", context.Canceled })
	if !errors.Is(err, context.Canceled) || n != 1 {
		t.Errorf("ended context: %d lookups, err %v; want to stop after 1", n, err)
	}
}

// A repository moved out of an organization while that organization's
// data is being deleted keeps its launchers, connections and settings:
// the refused move is noted, the deletion leaves them, and the move,
// delivered again once the deletion has finished, finds them (#2615).
// The organization's repository that stays loses all of them.
func TestRenameRepoDuringOrgDeletionKeepsItsData(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := db.pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	hosted := hostedTestSealer(t, orgKeysTestKey, db)
	// acme/app (77) moves to beta during the deletion; acme/web (78) stays.
	var all []settings.Settings
	for _, r := range []struct{ name, id string }{{"acme/app", "77"}, {"acme/web", "78"}} {
		l := testLauncher(t, "l-"+r.id, r.name)
		l.Host, l.RepoID = "github.com", r.id
		var err error
		if l.Sealed, err = hosted.SealOrg(ctx, "acme", l.ID, "s3cret"); err != nil {
			t.Fatal(err)
		}
		if err := db.SaveLauncher(ctx, l); err != nil {
			t.Fatal(err)
		}
		st := repoSettings(r.name, 3, now)
		st.Host, st.RepoID = "github.com", r.id
		all = append(all, st)
		if err := db.AddConnection(ctx, Connection{ID: "c-" + r.id, Level: "repo", LevelID: RepoKey("github.com", r.id), Integration: "fake",
			Repo: r.name, Audience: ConnectionAudienceAdmins, AddedBy: "octo", At: now, Changed: now}); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO level_settings (level_kind, level_key, setting, value, version) VALUES ('repo', $1, 'x', '1', 1)`, RepoKey("github.com", r.id))
	}
	// acme/docs (79) has only settings (no launcher or connection): its
	// move is refused and noted all the same.
	docs := repoSettings("acme/docs", 3, now)
	docs.Host, docs.RepoID = "github.com", "79"
	all = append(all, docs)
	exec(`INSERT INTO level_settings (level_kind, level_key, setting, value, version) VALUES ('repo', $1, 'x', '1', 1)`, RepoKey("github.com", "79"))
	if err := db.SaveSettings(ctx, all); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "acme", Host: "github.com", OwnerID: "7", By: "octo"}, now); err != nil {
		t.Fatal(err)
	}
	// The first batch runs the keys' stage (acme's key is its one row):
	// the deletion has started.
	if _, _, err := db.DeleteOrgBatch(ctx, now, 1); err != nil {
		t.Fatal(err)
	}
	for range 2 { // delivered twice: noted once
		if n, err := db.RenameRepo(ctx, "github.com", "77", "Beta/app"); !errors.Is(err, ErrMoveOrgDeleting) || n != 0 {
			t.Fatalf("moved during the deletion: %d, %v", n, err)
		}
	}
	if n, err := db.RenameRepo(ctx, "github.com", "79", "Beta/docs"); !errors.Is(err, ErrMoveOrgDeleting) || n != 0 {
		t.Fatalf("a repository with only settings moved during the deletion: %d, %v", n, err)
	}
	if n := count(`SELECT count(*) FROM org_delete_moves WHERE org = 'acme' AND host = 'github.com' AND repo_id = '79'`); n != 1 {
		t.Fatalf("the refused move of a repository with only settings noted %d times, want 1", n)
	}
	if strings.Contains(ErrMoveOrgDeleting.Error(), "minute") {
		t.Errorf("ErrMoveOrgDeleting promises a time: %q", ErrMoveOrgDeleting)
	}
	if n := count(`SELECT count(*) FROM org_delete_moves WHERE org = 'acme' AND host = 'github.com' AND repo_id = '77'`); n != 1 {
		t.Fatalf("the refused move noted %d times, want 1", n)
	}
	finishOrgDelete(t, db, now)
	if _, err := db.RenameRepo(ctx, "github.com", "77", "Beta/app"); err != nil {
		t.Fatalf("after the deletion finished: %v", err)
	}
	if _, err := db.RenameRepo(ctx, "github.com", "79", "Beta/docs"); err != nil {
		t.Fatalf("a repository with only settings, after the deletion finished: %v", err)
	}
	for q, want := range map[string]int{
		`SELECT count(*) FROM launchers WHERE repo = 'Beta/app' AND repo_id = '77'`:                      1,
		`SELECT count(*) FROM repo_settings WHERE repo = 'beta/app' AND repo_id = '77'`:                  1,
		`SELECT count(*) FROM connections WHERE repo = 'Beta/app' AND level_id = 'github.com:77'`:        1,
		`SELECT count(*) FROM level_settings WHERE level_kind = 'repo' AND level_key = 'github.com:77'`:  1,
		`SELECT count(*) FROM launchers WHERE repo_id = '78' OR lower(repo) LIKE 'acme/%'`:               0,
		`SELECT count(*) FROM repo_settings WHERE repo_id = '78' OR repo LIKE 'acme/%'`:                  0,
		`SELECT count(*) FROM connections WHERE level_id = 'github.com:78' OR lower(repo) LIKE 'acme/%'`: 0,
		`SELECT count(*) FROM level_settings WHERE level_kind = 'repo' AND level_key = 'github.com:78'`:  0,
		`SELECT count(*) FROM org_delete_moves WHERE host = 'github.com' AND repo_id = '77'`:             0,
		`SELECT count(*) FROM repo_settings WHERE repo = 'beta/docs' AND repo_id = '79'`:                 1,
		`SELECT count(*) FROM level_settings WHERE level_kind = 'repo' AND level_key = 'github.com:79'`:  1,
		`SELECT count(*) FROM org_delete_moves WHERE host = 'github.com' AND repo_id = '79'`:             0,
	} {
		if n := count(q); n != want {
			t.Errorf("%s = %d, want %d", q, n, want)
		}
	}
}

// A deletion of the organization's data that starts again forgets the
// moves an earlier one noted: it deletes what is under the organization's
// names now.
func TestOrgDeleteStartedAgainForgetsMoves(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	l := testLauncher(t, "l-77", "acme/app")
	l.Host, l.RepoID = "github.com", "77"
	var err error
	if l.Sealed, err = hostedTestSealer(t, orgKeysTestKey, db).SealOrg(ctx, "acme", l.ID, "s3cret"); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveLauncher(ctx, l); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "acme", Host: "github.com", OwnerID: "7", By: "octo"}, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.DeleteOrgBatch(ctx, now, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RenameRepo(ctx, "github.com", "77", "beta/app"); !errors.Is(err, ErrMoveOrgDeleting) {
		t.Fatalf("moved during the deletion: %v", err)
	}
	finishOrgDelete(t, db, now)
	// The move never came again; the organization's data is deleted again.
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "acme", Host: "github.com", OwnerID: "7", By: "octo"}, now); err != nil {
		t.Fatal(err)
	}
	finishOrgDelete(t, db, now)
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM launchers) + (SELECT count(*) FROM org_delete_moves)`).Scan(&n); err != nil || n != 0 {
		t.Errorf("launchers and notes left after the second deletion: %d, %v", n, err)
	}
}

// A renamed or moved repository's task webhook secret was sealed for its
// old name: the old name keeps nothing, and the new one needs a new
// secret (ErrTaskHookNeedsNew) until one is made, which then works. A
// rename that only changes case keeps the secret, a rename seen again
// changes nothing, and a secret another repository left under the new
// name is never let in for this one.
func TestRenameRepoTaskHookSecret(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	s := hostedTestSealer(t, orgKeysTestKey, db)
	var all []settings.Settings
	for _, r := range []struct{ name, id string }{{"acme/app", "42"}, {"beta/web", "9"}, {"gamma/a", "5"}} {
		st := repoSettings(r.name, 3, now)
		st.Host, st.RepoID = "github.com", r.id
		all = append(all, st)
	}
	if err := db.SaveSettings(ctx, all); err != nil {
		t.Fatal(err)
	}
	mk := func(repo string) string {
		t.Helper()
		plain, made, err := db.MakeTaskHookSecret(ctx, repo, s, now)
		if err != nil || !made {
			t.Fatalf("make %s: made %v, %v", repo, made, err)
		}
		return plain
	}
	app, web := mk("acme/app"), mk("beta/web")
	mk("gamma/b") // another repository's, from before

	// Moved to another organization.
	if _, err := db.RenameRepo(ctx, "github.com", "42", "NewOrg/App"); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM task_hook_secrets WHERE id = 'acme/app'`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("rows under the old name: %d, %v; want none", left, err)
	}
	if got, found, err := db.OpenTaskHookSecret(ctx, "acme/app", s); err != nil || found || got != "" {
		t.Fatalf("old name: %q, found %v, %v; want none", got, found, err)
	}
	if got, found, err := db.OpenTaskHookSecret(ctx, "neworg/app", s); !errors.Is(err, ErrTaskHookNeedsNew) || !found || got != "" {
		t.Fatalf("new name: %q, found %v, %v; want ErrTaskHookNeedsNew", got, found, err)
	}
	// Nothing for the re-seal to read: there's no secret.
	for _, table := range ServerSealedTables {
		if got, err := db.ServerSealedOrgSecrets(ctx, table, "", 100); err != nil || len(got) != 0 {
			t.Fatalf("%s to re-seal: %v, %v; want none", table, got, err)
		}
	}
	if got, err := db.ServerSealedValues(ctx, SealedTaskHooks, "", 100); err != nil || len(got) != 0 {
		t.Fatalf("server-sealed task webhooks: %v, %v; want none", got, err)
	}
	// The same rename seen again changes nothing, so a secret made after
	// it is kept.
	fresh := mk("neworg/app")
	if fresh == app {
		t.Fatal("the new secret is the old one")
	}
	if n, err := db.RenameRepo(ctx, "github.com", "42", "NewOrg/App"); err != nil || n != 0 {
		t.Fatalf("rename seen again: %d, %v", n, err)
	}
	if got, found, err := db.OpenTaskHookSecret(ctx, "NewOrg/App", s); err != nil || !found || got != fresh {
		t.Fatalf("after making a new one: found %v, %v, the new one %v", found, err, got == fresh)
	}

	// Only the case changes: same row, same seal, same secret.
	if _, err := db.RenameRepo(ctx, "github.com", "9", "Beta/Web"); err != nil {
		t.Fatal(err)
	}
	if got, found, err := db.OpenTaskHookSecret(ctx, "Beta/Web", s); err != nil || !found || got != web {
		t.Fatalf("case-only rename: found %v, %v, same %v", found, err, got == web)
	}

	// Onto a name with another repository's secret: not this one's.
	if _, err := db.RenameRepo(ctx, "github.com", "5", "gamma/b"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := db.OpenTaskHookSecret(ctx, "gamma/b", s); !errors.Is(err, ErrTaskHookNeedsNew) || !found {
		t.Fatalf("a name another repository left a secret under: found %v, %v; want ErrTaskHookNeedsNew", found, err)
	}
	// Rotating makes a new one too.
	rotated, err := db.RotateTaskHookSecret(ctx, "gamma/b", s, now)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, err := db.OpenTaskHookSecret(ctx, "gamma/b", s); err != nil || got != rotated {
		t.Fatalf("after rotating: %v, the new one %v", err, got == rotated)
	}
}

// #3644: a rename drops what was read of the repository's issue templates
// under its old name and under the new one, so each is read on first sight.
func TestRenameRepoDropsIssueTemplates(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	st := repoSettings("acme/app", 7, now)
	st.Host, st.RepoID = "github.com", "42"
	if err := db.SaveSettings(ctx, []settings.Settings{st}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"acme/app", "neworg/app", "acme/other"} {
		if _, err := db.SaveIssueTemplates(ctx, IssueTemplates{Repo: r, Commit: "c1", Seen: now}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.RenameRepo(ctx, "github.com", "42", "neworg/app"); err != nil {
		t.Fatal(err)
	}
	for r, want := range map[string]bool{"acme/app": false, "neworg/app": false, "acme/other": true} {
		if _, ok, err := db.IssueTemplatesOf(ctx, r); err != nil || ok != want {
			t.Fatalf("%s kept: %v (want %v), %v", r, ok, want, err)
		}
	}
}

// A run a person stopped stays stopped when its repository is renamed or
// moved: the stop follows the repository's ID, so a key for the new name
// still finds it and the old name no longer does (#4240). A start whose ID
// is already under the new name stays, and the rename still succeeds.
func TestStoppedStartFollowsRename(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 25, 6, 0, 0, 0, time.UTC)
	if _, err := db.pool.Exec(ctx, `INSERT INTO repo_settings (repo, settings, updated_at, host, repo_id) VALUES
		('acme/app', '{"repo":"acme/app","label":"app","min_agents":1,"max_agents":2,"target_merge_hours":1,"claim_minutes":30}', now(), 'github.com', '400')`); err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct{ repo, id string }{{"acme/app", "s-00000000a1"}, {"acme/app", "s-00000000a2"}, {"acme/other", "s-00000000a1"}} {
		st := launcher.Start{ID: s.id, Repo: s.repo, LauncherID: "l-aaaaaaaaaaaa", Role: launcher.RoleBuilder, Rule: "new_work",
			Reason: "Mergepace started you.", At: now.Add(-5 * time.Minute), Result: launcher.ResultSent}
		if err := db.AddStart(ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, err := db.StopStart(ctx, "acme/app", "s-00000000a1", now, "octo", 7); err != nil || !ok {
		t.Fatalf("stop: %v, %v", ok, err)
	}
	stopped := func(repo, id string) bool {
		t.Helper()
		got, err := db.StartStopped(ctx, repo, id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for i, to := range []string{"beta/app", "beta/renamed"} {
		if _, err := db.RenameRepo(ctx, "github.com", "400", to); err != nil {
			t.Fatalf("rename %d: %v", i, err)
		}
		if !stopped(to, "s-00000000a1") {
			t.Fatalf("after the rename to %s the stop isn't found under it", to)
		}
		if stopped(to, "s-00000000a2") {
			t.Fatalf("a start never stopped counts as stopped under %s", to)
		}
	}
	if stopped("acme/app", "s-00000000a1") {
		t.Fatal("the stop is still under the old name")
	}
	if stopped("acme/other", "s-00000000a1") {
		t.Fatal("another repository's start was stopped")
	}
}
