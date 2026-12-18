package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// A task's approved text is kept per repository (any case) and task, read
// by every server copy and after a restart (they share the database): an
// outside edit holds it with the editor's login, a person's approval
// releases it, and a task first seen keeps the row it already has (#5319).
func TestTaskTexts(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	read := func(repo string, tasks ...string) map[string]TaskText {
		t.Helper()
		got, err := db.TaskTexts(ctx, repo, tasks)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read("acme/app", "#1"); len(got) != 0 {
		t.Fatalf("nothing saved yet: %v", got)
	}
	if err := db.ApproveTaskText(ctx, "Acme/App", "#1", "k1", "octo", t0, t0); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", "#1", "#2")["#1"]; got.Approved != "k1" || got.ApprovedBy != "octo" || !got.ApprovedAt.Equal(t0) || !got.ApprovedHostAt.Equal(t0) || got.Held {
		t.Fatalf("approved: %+v", got)
	}
	if got := read("acme/other", "#1"); len(got) != 0 {
		t.Fatalf("another repository's tasks are its own: %v", got)
	}
	// An outside edit holds it and keeps the approved text.
	if err := db.HoldTaskText(ctx, "acme/app", "#1", "mallory", t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := read("ACME/app", "#1")["#1"]; !got.Held || got.EditedBy != "mallory" || got.Approved != "k1" {
		t.Fatalf("held: %+v", got)
	}
	// First seen again: the row it has stays.
	if err := db.SeenTaskTexts(ctx, "acme/app", map[string]string{"#1": "k9", "#2": "k2"}, t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	got := read("acme/app", "#1", "#2")
	if !got["#1"].Held || got["#1"].Approved != "k1" {
		t.Fatalf("a saved row was replaced by a first sight: %+v", got["#1"])
	}
	if got["#2"].Approved != "k2" || got["#2"].ApprovedBy != "" || got["#2"].Held {
		t.Fatalf("first seen: %+v", got["#2"])
	}
	// A person's approval releases it.
	if err := db.ApproveTaskText(ctx, "acme/app", "#1", "k3", "octo", t0.Add(3*time.Minute), t0.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", "#1")["#1"]; got.Held || got.EditedBy != "" || got.Approved != "k3" {
		t.Fatalf("approved again: %+v", got)
	}
	// Saves without their parts are refused.
	if err := db.ApproveTaskText(ctx, "acme/app", "#3", "", "octo", t0, t0); err == nil {
		t.Fatal("an approval without a text was saved")
	}
	if err := db.HoldTaskText(ctx, "acme/app", "", "x", t0); err == nil {
		t.Fatal("a hold without a task was saved")
	}
}

// Deliveries can come out of order: an approval older than a hold doesn't
// release it, and an edit older than a person's approval doesn't hold the
// text they approved after it. An edit older than the text saved on first
// sight holds all the same: nobody approved that text.
func TestTaskTextsOutOfOrder(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	held := func(task string) bool {
		t.Helper()
		got, err := db.TaskTexts(ctx, "acme/app", []string{task})
		if err != nil {
			t.Fatal(err)
		}
		return got[task].Held
	}
	// #1: held at 10, an approval from 5 arrives late.
	if err := db.HoldTaskText(ctx, "acme/app", "#1", "mallory", t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := db.ApproveTaskText(ctx, "acme/app", "#1", "k", "octo", t0.Add(5*time.Minute), t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !held("#1") {
		t.Fatal("an older approval released a newer hold")
	}
	// #2: approved at 10, an edit from 5 arrives late.
	if err := db.ApproveTaskText(ctx, "acme/app", "#2", "k", "octo", t0.Add(10*time.Minute), t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := db.HoldTaskText(ctx, "acme/app", "#2", "mallory", t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if held("#2") {
		t.Fatal("an edit older than a person's approval held it")
	}
	// #3: first seen at 10, an edit from 5 arrives late.
	if err := db.SeenTaskTexts(ctx, "acme/app", map[string]string{"#3": "k"}, t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := db.HoldTaskText(ctx, "acme/app", "#3", "mallory", t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !held("#3") {
		t.Fatal("an edit older than a first sight didn't hold it")
	}
}

// An Accept press is saved at the server's clock with the git host's time
// of the text accepted, and edits (the git host's times) are compared with
// that one (#5503). With the server's clock ahead, an edit just after the
// accepted text still holds it, and a writer's edit after it is still
// approved; with it behind, the press still ends the hold of an edit the
// accepted text has in it, the edit that made it included. An approval saved without a git host time
// doesn't stop a hold, nor does a first sight stop a person's approval.
func TestTaskTextsHostTime(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	host := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC) // the accepted text's updated_at
	ahead, behind := host.Add(5*time.Minute), host.Add(-5*time.Minute)
	row := func(task string) TaskText {
		t.Helper()
		got, err := db.TaskTexts(ctx, "acme/app", []string{task})
		if err != nil {
			t.Fatal(err)
		}
		return got[task]
	}
	// #1: Accept with the server ahead; an edit 30s after the text.
	if err := db.ApproveTaskText(ctx, "acme/app", "#1", "k", "octo", ahead, host); err != nil {
		t.Fatal(err)
	}
	if got := row("#1"); !got.ApprovedAt.Equal(ahead) || !got.ApprovedHostAt.Equal(host) {
		t.Fatalf("saved %+v", got)
	}
	if err := db.HoldTaskText(ctx, "acme/app", "#1", "mallory", host.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := row("#1"); !got.Held || got.EditedBy != "mallory" {
		t.Fatalf("an edit after the accepted text, before the press by the server's clock, didn't hold it: %+v", got)
	}
	// #2: the same, then a writer's edit 30s after the text.
	if err := db.ApproveTaskText(ctx, "acme/app", "#2", "k", "octo", ahead, host); err != nil {
		t.Fatal(err)
	}
	if err := db.ApproveTaskText(ctx, "acme/app", "#2", "k2", "octo", host.Add(30*time.Second), host.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := row("#2"); got.Approved != "k2" {
		t.Fatalf("a writer's edit after the accepted text wasn't approved: %+v", got)
	}
	// #3: held by an edit at host-1m; Accept of the text with it, the
	// server behind.
	if err := db.HoldTaskText(ctx, "acme/app", "#3", "mallory", host.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := db.ApproveTaskText(ctx, "acme/app", "#3", "k", "octo", behind, host); err != nil {
		t.Fatal(err)
	}
	if got := row("#3"); got.Held || got.Approved != "k" {
		t.Fatalf("Accept with the server behind didn't end the hold: %+v", got)
	}
	// #6: held by an edit whose delivery's time is the text's updated_at;
	// Accept of that text (the same git host time) ends the hold.
	if err := db.HoldTaskText(ctx, "acme/app", "#6", "mallory", host); err != nil {
		t.Fatal(err)
	}
	if err := db.ApproveTaskText(ctx, "acme/app", "#6", "k", "octo", ahead, host); err != nil {
		t.Fatal(err)
	}
	if got := row("#6"); got.Held {
		t.Fatalf("Accept of the text the edit made didn't end its hold: %+v", got)
	}
	// #4: approved with no git host time; an older edit arrives late.
	if err := db.ApproveTaskText(ctx, "acme/app", "#4", "k", "octo", host, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got := row("#4"); !got.ApprovedHostAt.IsZero() {
		t.Fatalf("saved a git host time that wasn't given: %+v", got)
	}
	if err := db.HoldTaskText(ctx, "acme/app", "#4", "mallory", host.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !row("#4").Held {
		t.Fatal("an approval without a git host time stopped a hold")
	}
	// #5: first seen at the server's clock, ahead; a writer's edit
	// before it by that clock.
	if err := db.SeenTaskTexts(ctx, "acme/app", map[string]string{"#5": "k"}, ahead); err != nil {
		t.Fatal(err)
	}
	if err := db.ApproveTaskText(ctx, "acme/app", "#5", "k2", "octo", host, host); err != nil {
		t.Fatal(err)
	}
	if got := row("#5"); got.Approved != "k2" || got.ApprovedBy != "octo" {
		t.Fatalf("a first sight stopped a person's approval: %+v", got)
	}
}

// At most maxTaskTexts rows are kept per repository: past it the oldest
// that aren't held go first, held ones stay, and other repositories keep
// theirs.
func TestTaskTextsCapped(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	if _, err := db.pool.Exec(ctx, `INSERT INTO task_label_edits (repo, task, approved_key, approved_at, changed_at)
		SELECT 'acme/app', '#' || n, 'k', $1::timestamptz + n * interval '1 second', $1::timestamptz + n * interval '1 second'
		FROM generate_series(2, $2::int) AS n`, t0, maxTaskTexts); err != nil {
		t.Fatal(err)
	}
	// The oldest row of all is held.
	if err := db.HoldTaskText(ctx, "acme/app", "#1", "mallory", t0); err != nil {
		t.Fatal(err)
	}
	if err := db.ApproveTaskText(ctx, "acme/other", "#1", "k", "octo", t0, t0); err != nil {
		t.Fatal(err)
	}
	if err := db.ApproveTaskText(ctx, "acme/app", "#new", "k", "octo", t0.Add(24*time.Hour), t0.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := db.TaskTexts(ctx, "acme/app", []string{"#1", "#2", "#3", "#new"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["#2"]; ok || !got["#1"].Held || len(got) != 3 {
		t.Fatalf("after the cap: %+v (want #2, the oldest not held, gone)", got)
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM task_label_edits WHERE repo = 'acme/app'`).Scan(&n); err != nil || n != maxTaskTexts {
		t.Fatalf("rows kept: %d, %v", n, err)
	}
	if other, err := db.TaskTexts(ctx, "acme/other", []string{"#1"}); err != nil || other["#1"].Approved != "k" {
		t.Fatalf("other repository: %v, %v", other, err)
	}
}

// More tasks than one query reads (maxTaskTextsRead) are all read and all
// saved: a held task past the first part stays held, and a task seen for
// the first time past it is saved, so a later edit of it still holds it.
// More than a repository keeps rows for is refused, never cut short
// (#5370).
func TestTaskTextsPastOneRead(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	n := maxTaskTextsRead + 500
	if _, err := db.pool.Exec(ctx, `INSERT INTO task_label_edits (repo, task, approved_key, approved_at, changed_at)
		SELECT 'acme/app', '#' || n, 'k', $1::timestamptz, $1::timestamptz FROM generate_series(1, $2::int) AS n`, t0, n); err != nil {
		t.Fatal(err)
	}
	last := fmt.Sprintf("#%d", n)
	if err := db.HoldTaskText(ctx, "acme/app", last, "mallory", t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	tasks := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		tasks = append(tasks, fmt.Sprintf("#%d", i))
	}
	got, err := db.TaskTexts(ctx, "acme/app", tasks)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != n || !got[last].Held || got[last].EditedBy != "mallory" {
		t.Fatalf("read %d of %d rows; %s: %+v (want all read, %s held)", len(got), n, last, got[last], last)
	}

	// First seen, more than one query saves: every one is saved.
	seen := map[string]string{}
	for i := 1; i <= n; i++ {
		seen[fmt.Sprintf("#new%d", i)] = "k"
	}
	if err := db.SeenTaskTexts(ctx, "acme/other", seen, t0); err != nil {
		t.Fatal(err)
	}
	var saved int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM task_label_edits WHERE repo = 'acme/other'`).Scan(&saved); err != nil || saved != n {
		t.Fatalf("saved %d of %d first seen, %v", saved, n, err)
	}

	// More than a repository keeps: refused, nothing read or saved.
	many := make([]string, maxTaskTexts+1)
	for i := range many {
		many[i] = fmt.Sprintf("#%d", i+1)
	}
	if got, err := db.TaskTexts(ctx, "acme/app", many); err == nil {
		t.Fatalf("read %d tasks past the cap; want an error so they are held", len(got))
	}
	tooMany := map[string]string{}
	for _, task := range many {
		tooMany[task+"x"] = "k"
	}
	if err := db.SeenTaskTexts(ctx, "acme/third", tooMany, t0); err == nil {
		t.Fatal("saved more first-seen tasks than a repository keeps")
	}
}

// Rows of tasks the router still lists (TaskTexts reads them) are kept over
// rows of closed tasks, however long ago they were first saved, and held
// rows stay last of all: past the cap a closed task's row goes, not an
// open task's (#5374). A row read within taskTextRefresh isn't written.
func TestTaskTextsOpenKept(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	// Every row is older than taskTextRefresh: open #1..#10 the oldest,
	// then a held closed #11, then closed #12.. in order.
	old := time.Now().UTC().Add(-30 * 24 * time.Hour).Truncate(time.Second)
	if _, err := db.pool.Exec(ctx, `INSERT INTO task_label_edits (repo, task, approved_key, approved_at, changed_at)
		SELECT 'acme/app', '#' || n, 'k', $1::timestamptz + n * interval '1 second', $1::timestamptz + n * interval '1 second'
		FROM generate_series(1, $2::int) AS n`, old, maxTaskTexts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `UPDATE task_label_edits SET edited_by = 'mallory', edited_at = changed_at
		WHERE repo = 'acme/app' AND task = '#11'`); err != nil {
		t.Fatal(err)
	}
	open := make([]string, 0, 10)
	for i := 1; i <= 10; i++ {
		open = append(open, fmt.Sprintf("#%d", i))
	}
	if got, err := db.TaskTexts(ctx, "acme/app", open); err != nil || len(got) != len(open) {
		t.Fatalf("read the open tasks: %d rows, %v", len(got), err)
	}
	// A row read recently isn't written again.
	var before, after time.Time
	if err := db.pool.QueryRow(ctx, `SELECT changed_at FROM task_label_edits WHERE repo = 'acme/app' AND task = '#1'`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if !before.After(old.Add(time.Duration(maxTaskTexts) * time.Second)) {
		t.Fatalf("#1 read but not kept as listed: changed_at %v", before)
	}
	if _, err := db.TaskTexts(ctx, "acme/app", []string{"#1"}); err != nil {
		t.Fatal(err)
	}
	if err := db.pool.QueryRow(ctx, `SELECT changed_at FROM task_label_edits WHERE repo = 'acme/app' AND task = '#1'`).Scan(&after); err != nil || !after.Equal(before) {
		t.Fatalf("#1 written again on a second read: %v → %v, %v", before, after, err)
	}

	// Two new rows past the cap: the oldest closed rows not held go.
	for _, task := range []string{"#new1", "#new2"} {
		if err := db.ApproveTaskText(ctx, "acme/app", task, "k", "octo", time.Now().UTC(), time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.TaskTexts(ctx, "acme/app", append(open, "#11", "#12", "#13", "#14", "#new1", "#new2"))
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range open {
		if _, ok := got[task]; !ok {
			t.Fatalf("open task %s dropped before closed ones", task)
		}
	}
	if !got["#11"].Held {
		t.Fatalf("held closed #11 dropped: %+v", got["#11"])
	}
	if _, ok := got["#12"]; ok {
		t.Fatal("#12, the oldest closed row not held, kept")
	}
	if _, ok := got["#13"]; ok {
		t.Fatal("#13, the next oldest closed row not held, kept")
	}
	if _, ok := got["#14"]; !ok {
		t.Fatal("#14 dropped; only two rows were over the cap")
	}
}
