package store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// A deletion whose batch keeps failing waits, longer after each failure
// in a row, while the other due deletions go on (#2027). One without a
// code host fails at the stages that need it, rather than counting them
// as done, and asking again with the code host lets it finish.
func TestDeleteOrgBatchFailingWaits(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	for _, q := range []string{
		`INSERT INTO events (at, repo, kind) VALUES (now(), 'aaa/app', 'x'), (now(), 'bbb/app', 'x')`,
		`INSERT INTO repo_settings (repo, settings, host, repo_id, updated_at) VALUES ('aaa/app', '{}', 'github.com', '11', now())`,
		`INSERT INTO level_settings (level_kind, level_key, setting, value, version) VALUES ('repo', 'github.com:11', 'x', '1', 1)`,
		// A worker key shared with another organization: aaa's
		// repositories go out of it, and it is cancelled.
		`INSERT INTO agent_tokens (nonce, repo, made_by, issued, expires, kind, role, repos, repo_ids, host)
			VALUES ('w-shared', '', 'octo', now(), now() + interval '1 day', 'worker', 'builder', '{zeta/app,aaa/app}', '{9,11}', 'github.com')`,
	} {
		if _, err := db.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	shared := func(nonce string) (repos []string, cancelled bool) {
		t.Helper()
		var at *time.Time
		if err := db.pool.QueryRow(ctx, `SELECT repos, cancelled FROM agent_tokens WHERE nonce = $1`, nonce).Scan(&repos, &at); err != nil {
			t.Fatal(err)
		}
		return repos, at != nil
	}
	// aaa is due first, with no code host; bbb a minute later.
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "aaa"}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "bbb", Host: "github.com", OwnerID: "2"}, now); err != nil {
		t.Fatal(err)
	}
	// Waiting for its code host isn't a failure (#2260): it is answered
	// as waiting, with no error, and bbb goes on in the same run.
	waited := false
	for range orgDeleteBatchCap {
		d, ok, err := db.DeleteOrgBatch(ctx, now, 100)
		if err != nil {
			t.Fatalf("failed: %q, %v", d.Org, err)
		}
		if !ok {
			break
		}
		if d.WaitsForHost {
			if d.Org != "aaa" || waited || d.Fails != 1 || d.Failed || !d.RetryAfter.Equal(now.Add(orgDeleteRetry)) {
				t.Fatalf("waits for its code host: %+v (waited before: %v)", d, waited)
			}
			waited = true
			continue
		}
		if d.Org != "bbb" && waited {
			t.Fatalf("%s taken again right after waiting", d.Org)
		}
	}
	if !waited {
		t.Fatal("aaa didn't wait for its code host")
	}
	// #2247: the wait is read with the deletion (every server copy backs
	// off the same); it isn't a failure, so the page doesn't say the last
	// batch didn't go through (#2437). bbb, which went through, has none.
	if d, _, _ := db.OrgDeleteOf(ctx, "aaa"); d.Fails != 1 || d.Failed || d.Retrying() || !d.RetryAfter.After(now) {
		t.Errorf("aaa: fails %d, failed %v, retry after %v; want 1, false, after %v", d.Fails, d.Failed, d.RetryAfter, now)
	}
	if d, _, _ := db.OrgDeleteOf(ctx, "bbb"); d.Fails != 0 || d.Retrying() || !d.RetryAfter.IsZero() {
		t.Errorf("bbb: fails %d, retry after %v; want none", d.Fails, d.RetryAfter)
	}
	if d, _, _ := db.OrgDeleteOf(ctx, "bbb"); d.Finished.IsZero() {
		t.Errorf("bbb waited behind aaa: %+v", d)
	}
	if d, _, _ := db.OrgDeleteOf(ctx, "aaa"); !d.Finished.IsZero() {
		t.Fatalf("aaa finished without its code host: %+v", d)
	}
	// Without its code host, everything that doesn't need it went before
	// it failed; its repositories' settings and levels are kept, to be
	// found once the code host is known.
	for q, want := range map[string]int{
		`SELECT count(*) FROM events WHERE repo = 'aaa/app'`:                    0,
		`SELECT count(*) FROM repo_settings WHERE repo = 'aaa/app'`:             1,
		`SELECT count(*) FROM level_settings WHERE level_key = 'github.com:11'`: 1,
	} {
		var n int
		if err := db.pool.QueryRow(ctx, q).Scan(&n); err != nil || n != want {
			t.Errorf("without the code host: %s = %d (%v), want %d", q, n, err, want)
		}
	}
	// The batch that ended without the code host kept what it did: the
	// shared key is trimmed and cancelled.
	if repos, cancelled := shared("w-shared"); !slices.Equal(repos, []string{"zeta/app"}) || !cancelled {
		t.Errorf("shared worker key without the code host: repos %v, cancelled %v; want [zeta/app], true", repos, cancelled)
	}
	var fails, stage int
	var retry time.Time
	if err := db.pool.QueryRow(ctx, `SELECT fails, retry_after, stage FROM org_deletes WHERE org = 'aaa'`).Scan(&fails, &retry, &stage); err != nil {
		t.Fatal(err)
	}
	if fails != 1 || !retry.Equal(now.Add(orgDeleteRetry)) || stage != 0 {
		t.Errorf("after one failure: %d fails, retry at %v, stage %d, want 1, %v and 0", fails, retry, stage, now.Add(orgDeleteRetry))
	}
	// A key shared with aaa made while it waits is cancelled at the next
	// try, which fails again and waits twice as long.
	if _, err := db.pool.Exec(ctx, `INSERT INTO agent_tokens (nonce, repo, made_by, issued, expires, kind, role, repos, repo_ids, host)
		VALUES ('w-later', '', 'octo', now(), now() + interval '1 day', 'worker', 'builder', '{aaa/app,zeta/web}', '{11,8}', 'github.com')`); err != nil {
		t.Fatal(err)
	}
	later := now.Add(orgDeleteRetry)
	if d, ok, err := db.DeleteOrgBatch(ctx, later, 100); err != nil || !ok || !d.WaitsForHost {
		t.Fatalf("the second time: %+v, %v, %v; want WaitsForHost", d, ok, err)
	}
	if repos, cancelled := shared("w-later"); !slices.Equal(repos, []string{"zeta/web"}) || !cancelled {
		t.Errorf("shared worker key made while waiting: repos %v, cancelled %v; want [zeta/web], true", repos, cancelled)
	}
	if err := db.pool.QueryRow(ctx, `SELECT fails, retry_after FROM org_deletes WHERE org = 'aaa'`).Scan(&fails, &retry); err != nil {
		t.Fatal(err)
	}
	if fails != 2 || !retry.Equal(later.Add(2*orgDeleteRetry)) {
		t.Errorf("after two failures: %d fails, retry at %v", fails, retry)
	}
	// Asked again with the code host: it goes on at once and finishes.
	// The total counted without it left out the rows it finds now, so
	// there is no number until it is done.
	if d, err := db.AskOrgDelete(ctx, OrgDelete{Org: "aaa", Host: "github.com", OwnerID: "1"}, later); err != nil || !d.Counting {
		t.Fatalf("asked again with the code host: %+v, %v; want Counting", d, err)
	}
	// Its failures in a row are cleared with the wait (#2328), so the page
	// no longer says it is retrying.
	if d, _, _ := db.OrgDeleteOf(ctx, "aaa"); d.Fails != 0 || d.Retrying() || !d.RetryAfter.IsZero() {
		t.Errorf("asked again: fails %d, retry after %v; want none", d.Fails, d.RetryAfter)
	}
	var d OrgDelete
	for range 200 {
		var ok bool
		var err error
		if d, ok, err = db.DeleteOrgBatch(ctx, later, 100); err != nil || !ok {
			t.Fatalf("after asking again: %+v, %v, %v", d, ok, err)
		}
		if !d.Finished.IsZero() {
			break
		}
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM level_settings WHERE level_key = 'github.com:11'`).Scan(&n); err != nil || n != 0 || d.Finished.IsZero() {
		t.Errorf("aaa: %d repository levels left (%v), %+v", n, err, d)
	}
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM repo_settings WHERE repo = 'aaa/app'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("aaa: %d repository settings left (%v)", n, err)
	}
}

// A batch cut off because its caller's time ran out (the runner's run
// ended, or the server is stopping) isn't a failure: the deletion doesn't
// wait. One that runs out of its own time is (#2204). Both are cut off
// once the batch has picked the deletion (orgBatchOpts.picked), not by the
// clock (#2317).
func TestDeleteOrgBatchCutOff(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := db.pool.Exec(ctx, `INSERT INTO launchers (id, repo, kind, role, url, secret, created) VALUES ('l1', 'acme/app', 'webhook', 'builder', 'https://x.example', '\x01', now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "acme", Host: "github.com", OwnerID: "7"}, now); err != nil {
		t.Fatal(err)
	}
	state := func() (fails int, retry *time.Time) {
		t.Helper()
		if err := db.pool.QueryRow(ctx, `SELECT fails, retry_after FROM org_deletes WHERE org = 'acme'`).Scan(&fails, &retry); err != nil {
			t.Fatal(err)
		}
		return fails, retry
	}
	// The pool's one connection: the cut-off batch takes it.
	pid := func() (n int32) {
		t.Helper()
		if err := db.pool.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := pid()
	cctx, cancel := context.WithCancel(ctx)
	_, _, err := db.deleteOrgBatch(cctx, now, 5, orgBatchOpts{picked: func(func()) { cancel() }})
	if err == nil {
		t.Fatal("a batch cut off reported no error")
	}
	// It rolled back on its own time (#2328): its connection goes back to
	// the pool and is used again, rather than being dropped with the
	// transaction still open on it.
	if after := pid(); after != before {
		t.Errorf("the cut-off batch's connection was dropped: next query on connection %d, want %d", after, before)
	}
	if fails, retry := state(); fails != 0 || retry != nil {
		t.Errorf("cut off by its caller: %d fails, retry at %v; want none", fails, retry)
	}
	// The cut-off batch rolled back on its own time, not its ended
	// context, so it has let go of the deletion already: another copy's
	// next batch doesn't skip it (SKIP LOCKED). NOWAIT fails at once if
	// the row is still held; the timeout ends the check if the database
	// doesn't answer.
	lctx, lcancel := context.WithTimeout(ctx, 10*time.Second)
	defer lcancel()
	if _, err := db.pool.Exec(lctx, `SELECT org FROM org_deletes WHERE org = 'acme' FOR UPDATE NOWAIT`); err != nil {
		t.Fatalf("the cut-off batch still holds the deletion: %v", err)
	}
	if _, _, err = db.deleteOrgBatch(ctx, now, 5, orgBatchOpts{picked: func(slow func()) { slow() }}); !errors.Is(err, errOrgBatchSlow) {
		t.Errorf("too slow: %v, want errOrgBatchSlow", err)
	}
	if fails, retry := state(); fails != 1 || retry == nil {
		t.Errorf("too slow: %d fails, retry at %v; want 1 and a time", fails, retry)
	}
	if d, _, _ := db.OrgDeleteOf(ctx, "acme"); !d.Failed || !d.Retrying() {
		t.Errorf("too slow: %+v; want Retrying", d)
	}
}

// #2437: without its code host, a batch that really failed says so
// (Retrying), and one that then waits for its code host doesn't, while the
// back-off keeps growing over both, as before.
func TestDeleteOrgNoHostFailureApartFromWait(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "aaa"}, now); err != nil {
		t.Fatal(err)
	}
	read := func(when string, fails int, failed bool, retry time.Time) {
		t.Helper()
		d, found, err := db.OrgDeleteOf(ctx, "aaa")
		if err != nil || !found {
			t.Fatalf("%s: %v, found %v", when, err, found)
		}
		if d.Fails != fails || d.Failed != failed || d.Retrying() != failed || !d.RetryAfter.Equal(retry) {
			t.Errorf("%s: fails %d, failed %v, retrying %v, retry at %v; want %d, %v, %v, %v",
				when, d.Fails, d.Failed, d.Retrying(), d.RetryAfter, fails, failed, failed, retry)
		}
	}
	slow := orgBatchOpts{picked: func(slow func()) { slow() }}
	// A real failure, without the code host: the page says so.
	if _, _, err := db.deleteOrgBatch(ctx, now, 100, slow); !errors.Is(err, errOrgBatchSlow) {
		t.Fatalf("first batch: %v, want errOrgBatchSlow", err)
	}
	at := now.Add(orgDeleteRetry)
	read("after a failure", 1, true, at)
	// The next batches go through (the secrets, then the count, one stage
	// each) and the last waits for its code host: not a failure, and it
	// backs off as a failure would.
	var d OrgDelete
	for range 2 * len(orgDeleteStages) {
		var ok bool
		var err error
		if d, ok, err = db.DeleteOrgBatch(ctx, at, 100); err != nil || !ok {
			t.Fatalf("batch: %+v, %v, %v", d, ok, err)
		}
		if d.WaitsForHost {
			break
		}
	}
	if !d.WaitsForHost || d.Failed || d.Retrying() {
		t.Fatalf("answered %+v; want WaitsForHost, not Retrying", d)
	}
	next := at.Add(orgDeleteRetry)
	read("after waiting for its code host", 1, false, next)
	// Failing next says so again, and the wait grows over both, as before.
	if _, _, err := db.deleteOrgBatch(ctx, next, 100, slow); !errors.Is(err, errOrgBatchSlow) {
		t.Fatalf("third batch: %v, want errOrgBatchSlow", err)
	}
	read("after failing again", 2, true, next.Add(2*orgDeleteRetry))
	// Asked again: nothing failed any more.
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "aaa", Host: "github.com", OwnerID: "1"}, next); err != nil {
		t.Fatal(err)
	}
	read("asked again", 0, false, time.Time{})
}

// The failure a batch notes after its rollback applies only if no other
// server copy moved the deletion on meanwhile (#2204).
func TestNoteOrgDeleteFailGuarded(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := db.pool.Exec(ctx, `INSERT INTO launchers (id, repo, kind, role, url, secret, created) VALUES ('l1', 'acme/app', 'webhook', 'builder', 'https://x.example', '\x01', now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "acme", Host: "github.com", OwnerID: "7"}, now); err != nil {
		t.Fatal(err)
	}
	// What a batch read before it failed; another copy's good batch then
	// deletes the launcher.
	before := orgDeleteSeen{}
	if d, ok, err := db.DeleteOrgBatch(ctx, now, 5); err != nil || !ok || d.Done != 1 {
		t.Fatalf("good batch: %+v, %v, %v", d, ok, err)
	}
	var fails int
	var stage int
	var countStage *int
	var lastPass bool
	var done int64
	read := func() {
		t.Helper()
		if err := db.pool.QueryRow(ctx, `SELECT fails, stage, done, count_stage, last_pass FROM org_deletes WHERE org = 'acme'`).Scan(&fails, &stage, &done, &countStage, &lastPass); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.noteOrgDeleteFail(ctx, "acme", now, before); err != nil {
		t.Fatal(err)
	}
	read()
	if fails != 0 {
		t.Errorf("a failure from before a good batch was noted: %d fails", fails)
	}
	// One that read the deletion as it is now is noted.
	if err := db.noteOrgDeleteFail(ctx, "acme", now, orgDeleteSeen{fails: fails, stage: stage, done: done, countStage: countStage, lastPass: lastPass}); err != nil {
		t.Fatal(err)
	}
	read()
	if fails != 1 {
		t.Errorf("a current failure wasn't noted: %d fails", fails)
	}
	// A batch that counts a stage and then fails (here: at the commit,
	// as the count's own transaction is cut off) still notes it: what it
	// read is kept, not the count stage it moved on.
	if _, err := db.pool.Exec(ctx, `UPDATE org_deletes SET fails = 0, retry_after = NULL WHERE org = 'acme'`); err != nil {
		t.Fatal(err)
	}
	read()
	if countStage == nil {
		t.Fatal("not counting after the secrets")
	}
	if _, err := db.pool.Exec(ctx, `CREATE FUNCTION fail_org_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no'; END $$;
		CREATE TRIGGER fail_org_delete BEFORE UPDATE ON org_deletes FOR EACH ROW WHEN (NEW.fails = 0 AND NEW.count_stage IS DISTINCT FROM OLD.count_stage) EXECUTE FUNCTION fail_org_delete()`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.DeleteOrgBatch(ctx, now, 5); err == nil {
		t.Fatal("the batch didn't fail")
	}
	read()
	if fails != 1 {
		t.Errorf("a failure after counting a stage wasn't noted: %d fails", fails)
	}
}

// A stage too slow to count leaves the total unknown (Counting stays
// true, so the pages say "Deleting…" with no number), and the deletion
// goes on and finishes (#2204).
func TestDeleteOrgSlowCount(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	slowCount := orgBatchOpts{countTime: 100 * time.Millisecond}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	for _, q := range []string{
		`INSERT INTO events (at, repo, kind) VALUES (now(), 'acme/app', 'x'), (now(), 'acme/app', 'y')`,
	} {
		if _, err := db.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "acme", Host: "github.com", OwnerID: "7"}, now); err != nil {
		t.Fatal(err)
	}
	// Events can't be read while the total is counted.
	lock, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Exec(ctx, `LOCK TABLE events IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	var d OrgDelete
	for i := 0; i == 0 || d.Counting; i++ {
		var stage int
		var countStage *int
		if err := db.pool.QueryRow(ctx, `SELECT stage, count_stage FROM org_deletes WHERE org = 'acme'`).Scan(&stage, &countStage); err != nil {
			t.Fatal(err)
		}
		if i > 0 && countStage == nil {
			break
		}
		if i > 2*len(orgDeleteStages) {
			t.Fatalf("still counting: %+v", d)
		}
		var ok bool
		if d, ok, err = db.deleteOrgBatch(ctx, now, 5, slowCount); err != nil || !ok {
			t.Fatalf("counting: %+v, %v, %v", d, ok, err)
		}
	}
	_ = lock.Rollback(ctx)
	if !d.Counting {
		t.Errorf("counted with a stage too slow to count: %+v", d)
	}
	for range 200 {
		var ok bool
		if d, ok, err = db.deleteOrgBatch(ctx, now, 5, slowCount); err != nil || !ok {
			t.Fatalf("after counting: %+v, %v, %v", d, ok, err)
		}
		if !d.Finished.IsZero() {
			break
		}
		if !d.Counting {
			t.Fatalf("the total is shown though a stage wasn't counted: %+v", d)
		}
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE repo = 'acme/app'`).Scan(&n); err != nil || n != 0 || d.Finished.IsZero() || d.Done != 2 {
		t.Errorf("after a slow count: %d events left (%v), %+v", n, err, d)
	}
}

// byteOrdered reads the database's collation only: a column keysOf reads
// with a collation of its own (a migration adding COLLATE) would make the
// bounded scan miss rows, so none may have one (#2204).
func TestOrgDeleteKeysNoCollation(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	tables := map[string]bool{}
	for _, st := range orgDeleteStages {
		if st.key != "" && st.keys == nil {
			tables[st.table] = true
		}
	}
	rows, err := db.pool.Query(ctx, `SELECT table_name || '.' || column_name || ' ' || collation_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = ANY($1) AND collation_name IS NOT NULL`, slices.Collect(maps.Keys(tables)))
	if err != nil {
		t.Fatal(err)
	}
	cols, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if len(cols) > 0 {
		t.Errorf("columns with a collation of their own: %v; keysOf's bounded scan (byteOrdered) would miss rows: drop the COLLATE, or make byteOrdered read it", cols)
	}
}

// The keys of an organization's rows are read from its stretch of the
// index only, and every one is found whatever the database's collation
// (#2027): names in another case, organizations whose names start the
// same, ones ending in z or 9, and ones that language collations sort
// past the byte-order upper bound (Danish "kaa", Estonian "ay", Czech
// "ach"), where the walk isn't bounded.
func TestOrgDeleteKeysRange(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ org, from, to string }{
		{"acme", "acme", "acmf"},
		{"acmz", "acmz", "acn"},
		{"a-z9", "a-z9", "b"},
		{"zz", "zz", ""},
	} {
		from, to, bounded := orgKeyRange(c.org, true)
		if from != c.from || to != c.to || bounded != (c.to != "") {
			t.Errorf("orgKeyRange(%q) = %q, %q, %v", c.org, from, to, bounded)
		}
	}
	if from, _, _ := orgKeyRange("acme", false); from != "ACME" {
		t.Errorf("names kept in their case start at %q", from)
	}
	for _, c := range []struct {
		provider, collate string
		want              bool
	}{
		{"", "C", true}, {"c", "POSIX", true}, {"c", "C.UTF-8", true}, {"c", "C.utf8", true}, {"b", "C", true},
		{"c", "en_US.UTF-8", false}, {"c", "da_DK.UTF-8", false}, {"i", "C.UTF-8", false}, {"x", "C", false},
	} {
		if got := byteOrderCollation(c.provider, c.collate); got != c.want {
			t.Errorf("byteOrderCollation(%q, %q) = %v, want %v", c.provider, c.collate, got, c.want)
		}
	}
	for _, c := range []struct {
		kind, options string
		byteOrder     bool
	}{
		{"C", "TEMPLATE template0 ENCODING 'UTF8' LC_COLLATE 'C' LC_CTYPE 'C'", true},
		{"ICU", "TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER icu ICU_LOCALE 'en-US' LOCALE 'C.UTF-8'", false},
		// Punctuation ignored at first: "acme/b" sorts as "acmeb".
		{"ICU shifted", "TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER icu ICU_LOCALE 'und-u-ka-shifted' LOCALE 'C.UTF-8'", false},
		// "aa" sorts after "z": "kaa/x" comes after "kab".
		{"ICU Danish", "TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER icu ICU_LOCALE 'da' LOCALE 'C.UTF-8'", false},
		// "z" sorts between "s" and "t": "ay/x" comes after "az".
		{"ICU Estonian", "TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER icu ICU_LOCALE 'et' LOCALE 'C.UTF-8'", false},
		// "ch" sorts after "h": "ach/x" comes after "aci".
		{"ICU Czech", "TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER icu ICU_LOCALE 'cs' LOCALE 'C.UTF-8'", false},
		// "cs" is one letter: "cS/x" comes before "CS".
		{"ICU Hungarian", "TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER icu ICU_LOCALE 'hu' LOCALE 'C.UTF-8'", false},
	} {
		t.Run(c.kind, func(t *testing.T) {
			t.Parallel()
			if c.kind != "C" {
				needICU(t)
			}
			db := testDBWith(t, c.options)
			ctx := context.Background()
			byteOrder := db.byteOrdered(ctx)
			if byteOrder != c.byteOrder || db.byteOrdered(ctx) != byteOrder {
				t.Errorf("byte order: %v, want %v", byteOrder, c.byteOrder)
			}
			repos := []string{"ACME/a", "Acme/b", "acme/c", "acme/z-9", "acmea/x", "acme-two/x", "acmeb/x", "a/x", "acm/x", "acmf/x", "zeta/x", "acmz/x", "acmz9/x", "acn/x", "9/x",
				"kaa/x", "Kaa/y", "kaA/v", "kab/x", "ay/x", "az/x", "ach/x", "aci/x", "cS/x", "ct/x"}
			for _, r := range repos {
				if _, err := db.pool.Exec(ctx, `INSERT INTO repo_settings (repo, settings, updated_at) VALUES ($1, '{}', now())`, r); err != nil {
					t.Fatal(err)
				}
				if _, err := db.pool.Exec(ctx, `INSERT INTO launchers (id, repo, kind, role, url, secret, created) VALUES ($1, $2, 'webhook', 'builder', 'https://x.example', '\x01', now())`, "l-"+r, r); err != nil {
					t.Fatal(err)
				}
			}
			for _, w := range []struct {
				org        string
				saved, low string
			}{
				{"acme", "[ACME/a Acme/b acme/c acme/z-9]", "[acme/a acme/b acme/c acme/z-9]"},
				{"acmz", "[acmz/x]", "[acmz/x]"},
				{"9", "[9/x]", "[9/x]"},
				{"acme-two", "[acme-two/x]", "[acme-two/x]"},
				{"zeta", "[zeta/x]", "[zeta/x]"},
				{"zz", "[]", "[]"},
				// Danish: "kaA/v" sorts before "KAA".
				{"kaa", "[kaA/v kaa/x Kaa/y]", "[kaa/v kaa/x kaa/y]"},
				{"cs", "[cS/x]", "[cs/x]"},
				{"ay", "[ay/x]", "[ay/x]"},
				{"ach", "[ach/x]", "[ach/x]"},
			} {
				for _, st := range []orgDeleteStage{{table: "repo_settings", key: "repo"}, {table: "launchers", key: "lower(repo)"}} {
					err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
						keys, err := st.keysOf(ctx, tx, OrgDelete{Org: w.org, byteOrder: byteOrder})
						if err != nil {
							return err
						}
						slices.SortFunc(keys, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
						want := w.saved
						if st.key != "repo" {
							want = w.low
						}
						if got := fmt.Sprint(keys); got != want {
							t.Errorf("%s of %s: %s, want %s", st.table, w.org, got, want)
						}
						return nil
					})
					if err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

// #2247: UninstallConfirmed reads the check as DeleteOrgBatch picks it: a
// check since the deletion fell due and within the hour.
func TestOrgDeleteUninstallConfirmed(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name         string
		due, checked time.Time
		want         bool
	}{
		{"never checked", now.Add(-time.Hour), time.Time{}, false},
		{"checked a minute ago", now.Add(-2 * time.Hour), now.Add(-time.Minute), true},
		{"checked over an hour ago", now.Add(-3 * time.Hour), now.Add(-time.Hour - time.Second), false},
		{"checked an hour ago, to the second", now.Add(-3 * time.Hour), now.Add(-time.Hour), true},
		{"checked before it fell due", now.Add(-time.Minute), now.Add(-2 * time.Minute), false},
		{"checked as it fell due", now.Add(-time.Minute), now.Add(-time.Minute), true},
	} {
		d := OrgDelete{Reason: OrgDeleteUninstalled, Due: tc.due, Checked: tc.checked}
		if got := d.UninstallConfirmed(now); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
