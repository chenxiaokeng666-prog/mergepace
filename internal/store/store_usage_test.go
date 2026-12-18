package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/usage"
)

func TestUsageReports(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 1, 11, 0, 0, 0, time.UTC)
	meta := UsageMeta{ReceivedAt: at, Agent: "octo/builder-a", Login: "octo"}

	r := fullReport("acme/app", "rep-1")
	id, isNew, err := db.AddUsageReport(ctx, r, meta)
	if err != nil || !isNew || id == 0 {
		t.Fatalf("first: id %d, new %v, %v", id, isNew, err)
	}
	got, err := db.UsageReports(ctx, "ACME/app", at, at.Add(time.Second))
	if err != nil || len(got) != 1 {
		t.Fatalf("reports = %+v, %v", got, err)
	}
	u := got[0]
	want := r
	want.Agent, want.Run = "octo/builder-a", "" // the stable name; the run ID is never stored
	hash := usage.RunHash("session-1234")
	if !reflect.DeepEqual(u.Report, want) {
		t.Errorf("report read back:\n got %+v\nwant %+v", u.Report, want)
	}
	if u.ID != id || !u.ReceivedAt.Equal(at) || u.Login != "octo" || !reflect.DeepEqual(u.RunHash, hash[:]) {
		t.Errorf("stored report = %+v", u)
	}
	// A new report is stored as not ignored (the columns' defaults).
	var by string
	var ignoredAt *time.Time
	if err := db.pool.QueryRow(ctx, `SELECT ignored_by, ignored_at FROM usage_reports WHERE id = $1`, id).Scan(&by, &ignoredAt); err != nil || by != "" || ignoredAt != nil {
		t.Errorf("new report ignored by %q at %v, %v", by, ignoredAt, err)
	}
	if !reflect.DeepEqual(*u.Plan[0].UsedPercent, 23.5) || *u.Tokens.Reasoning != 0 || u.Models[1].Written != nil {
		t.Errorf("numbers: plan %v, reasoning %v, model-b written %v (want not known)", u.Plan[0].UsedPercent, u.Tokens.Reasoning, u.Models[1].Written)
	}
	var runText int
	db.pool.QueryRow(ctx, `SELECT count(*) FROM usage_reports WHERE position('session-1234'::bytea IN coalesce(run, ''::bytea)) > 0 OR models::text LIKE '%session%'`).Scan(&runText)
	if runText != 0 {
		t.Error("the run ID is stored as text")
	}

	// The same report_id again, in any case of the repository, from the
	// same sender (in any case) for the same start: a repeat, the stored
	// report unchanged.
	again := fullReport("Acme/App", "rep-1")
	again.Steps = num(1)
	id2, isNew, err := db.AddUsageReport(ctx, again, UsageMeta{ReceivedAt: at.Add(time.Minute), Login: "OCTO"})
	if err != nil || isNew || id2 != id {
		t.Fatalf("repeat: id %d (want %d), new %v, %v", id2, id, isNew, err)
	}
	// The same report_id from another sender (the server token's "" is
	// one too) or for another start: refused, nothing stored (#1644).
	otherStart := fullReport("acme/app", "rep-1")
	otherStart.StartID = "s-0000beef"
	noStart := fullReport("acme/app", "rep-1")
	noStart.StartID = ""
	for name, c := range map[string]struct {
		r     usage.Report
		login string
	}{
		"another login": {again, "mallory"},
		"the server":    {again, ""},
		"another start": {otherStart, "octo"},
		"no start":      {noStart, "octo"},
	} {
		if id, isNew, err := db.AddUsageReport(ctx, c.r, UsageMeta{ReceivedAt: at.Add(time.Minute), Login: c.login}); !errors.Is(err, ErrReportIDTaken) || isNew || id != 0 {
			t.Errorf("%s: id %d, new %v, %v (want ErrReportIDTaken)", name, id, isNew, err)
		}
	}
	all, _ := db.UsageReports(ctx, "acme/app", at.Add(-time.Hour), at.Add(time.Hour))
	if len(all) != 1 || *all[0].Steps != 84 {
		t.Fatalf("after a repeat: %d reports, steps %v", len(all), all[0].Steps)
	}
	// The same report_id in another repository is new.
	if id3, isNew, err := db.AddUsageReport(ctx, fullReport("acme/other", "rep-1"), meta); err != nil || !isNew || id3 == id {
		t.Fatalf("another repository: id %d, new %v, %v", id3, isNew, err)
	}

	// A report with the fewest fields: everything else not known.
	small := usage.Report{Repo: "acme/app", ReportID: "rep-2", StartID: "s-7f3c", Kind: "snapshot", Tokens: usage.Tokens{Written: num(5)}}
	if _, isNew, err := db.AddUsageReport(ctx, small, UsageMeta{ReceivedAt: at.Add(2 * time.Minute)}); err != nil || !isNew {
		t.Fatalf("small report: %v, %v", isNew, err)
	}
	starts, err := db.StartReports(ctx, "acme/APP", "s-7f3c")
	if err != nil || len(starts) != 2 || starts[0].ID != id {
		t.Fatalf("start's reports = %+v, %v", starts, err)
	}
	if s := starts[1]; !reflect.DeepEqual(s.Report, small) || s.RunHash != nil || s.Login != "" {
		t.Errorf("small report read back:\n got %+v\nwant %+v", s.Report, small)
	}
	if none, err := db.StartReports(ctx, "acme/app", ""); err != nil || none != nil {
		t.Errorf("no start ID: %v, %v", none, err)
	}
	// The period: from included, to excluded.
	if got, _ := db.UsageReports(ctx, "acme/app", at.Add(time.Second), at.Add(2*time.Minute)); len(got) != 0 {
		t.Errorf("period without reports gave %d", len(got))
	}

	// Refused: an invalid report, or no time received.
	if _, _, err := db.AddUsageReport(ctx, usage.Report{Repo: "acme/app", ReportID: "rep-3"}, meta); err == nil {
		t.Error("a report without a token count was stored")
	}
	if _, _, err := db.AddUsageReport(ctx, fullReport("acme/app", "rep-4"), UsageMeta{}); err == nil {
		t.Error("a report without a received time was stored")
	}
}

func TestIgnoreUsageReport(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 1, 11, 0, 0, 0, time.UTC)
	rep := fullReport("acme/app", "rep-1")
	id, _, err := db.AddUsageReport(ctx, rep, UsageMeta{ReceivedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	kept, _, err := db.AddUsageReport(ctx, fullReport("acme/app", "rep-2"), UsageMeta{ReceivedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := db.IgnoreUsageReport(ctx, "Acme/App", id, "octo", at.Add(time.Hour), nil); err != nil || got != (IgnoredReport{Found: true, Now: true, StartID: rep.StartID}) {
		t.Fatalf("ignore: %+v, %v", got, err)
	}
	// Again by someone else: nothing changes, the first stays.
	if got, err := db.IgnoreUsageReport(ctx, "acme/app", id, "mona", at.Add(2*time.Hour), nil); err != nil || got != (IgnoredReport{Found: true, StartID: rep.StartID}) {
		t.Fatalf("ignore again: %+v, %v", got, err)
	}
	var by string
	var when time.Time
	if err := db.pool.QueryRow(ctx, `SELECT ignored_by, ignored_at FROM usage_reports WHERE id = $1`, id).Scan(&by, &when); err != nil {
		t.Fatal(err)
	}
	if by != "octo" || !when.Equal(at.Add(time.Hour)) {
		t.Fatalf("ignored by %q at %v", by, when)
	}
	// Every read for numbers leaves it out; the other report stays.
	got, err := db.UsageReports(ctx, "acme/app", at, at.Add(time.Second))
	if err != nil || len(got) != 1 || got[0].ID != kept {
		t.Fatalf("UsageReports after ignoring: %+v, %v", got, err)
	}
	if got, err := db.StartReports(ctx, "acme/app", rep.StartID); err != nil || len(got) != 1 || got[0].ID != kept {
		t.Fatalf("StartReports after ignoring: %+v, %v", got, err)
	}
	// Another repository's report, or none: not found, nothing changed.
	if got, err := db.IgnoreUsageReport(ctx, "acme/other", kept, "octo", at, nil); err != nil || got.Found {
		t.Errorf("another repository: %+v, %v", got, err)
	}
	if got, err := db.IgnoreUsageReport(ctx, "acme/app", id+100, "octo", at, nil); err != nil || got.Found {
		t.Errorf("no such report: %+v, %v", got, err)
	}
	if _, err := db.IgnoreUsageReport(ctx, "acme/app", kept, " ", at, nil); err == nil {
		t.Error("ignored by nobody")
	}
	if got, _ := db.UsageReports(ctx, "acme/app", at, at.Add(time.Second)); len(got) != 1 {
		t.Errorf("a refused ignore changed a report: %+v", got)
	}
}

func TestDeleteOldUsage(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	keep, gone := now.Add(-KeepUsage+24*time.Hour), now.Add(-KeepUsage-24*time.Hour)
	bKeep, bGone := now.Add(-KeepUsageBuckets+24*time.Hour), now.Add(-KeepUsageBuckets-24*time.Hour)
	for _, c := range []struct {
		id string
		at time.Time
	}{{"keep", keep}, {"gone", gone}} {
		rep := fullReport("acme/app", c.id)
		rep.StartedAt, rep.EndedAt = "", "" // received long ago: its times would be in the future
		if _, _, err := db.AddUsageReport(ctx, rep, UsageMeta{ReceivedAt: c.at}); err != nil {
			t.Fatal(err)
		}
	}
	for _, in := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO usage_reservations (repo, start_id, kind, created) VALUES ('acme/app', 'keep', 'task', $1), ('acme/app', 'gone', 'task', $2)`, []any{keep, gone}},
		{`INSERT INTO usage_assumed (repo, start_id, amount, written_at) VALUES ('acme/app', 'keep', 1, $1), ('acme/app', 'gone', 1, $2)`, []any{keep, gone}},
		{`INSERT INTO usage_buckets (level_kind, level_key, bucket, reported) VALUES ('repository', 'keep', $1, 1), ('repository', 'gone', $2, 1)`, []any{bKeep, bGone}},
	} {
		if _, err := db.pool.Exec(ctx, in.sql, in.args...); err != nil {
			t.Fatalf("%s: %v", in.sql, err)
		}
	}
	n, err := db.DeleteOldUsage(ctx, now, KeepUsage)
	if err != nil || n != 4 {
		t.Fatalf("deleted %d, %v; want 4", n, err)
	}
	for table, col := range map[string]string{"usage_reports": "report_id", "usage_reservations": "start_id", "usage_assumed": "start_id", "usage_buckets": "level_key"} {
		var left string
		if err := db.pool.QueryRow(ctx, "SELECT coalesce(string_agg("+col+", ','), '') FROM "+table).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left != "keep" {
			t.Errorf("%s kept %q, want keep", table, left)
		}
	}
	if n, err := db.DeleteOldUsage(ctx, now, KeepUsage); err != nil || n != 0 {
		t.Errorf("second run: %d, %v", n, err)
	}
}

// The same report_id sent from two connections at once is stored once; both
// get its id.
func TestUsageReportSentTwiceAtOnce(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	other, err := Open(ctx, db.pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	at := time.Date(2026, 11, 1, 11, 0, 0, 0, time.UTC)
	for i := 0; i < 10; i++ {
		r := fullReport("acme/app", fmt.Sprintf("race-%d", i))
		type res struct {
			id    int64
			isNew bool
			err   error
		}
		out := make(chan res, 2)
		start := make(chan struct{})
		for _, d := range []*DB{db, other} {
			go func() {
				<-start
				id, isNew, err := d.AddUsageReport(ctx, r, UsageMeta{ReceivedAt: at})
				out <- res{id, isNew, err}
			}()
		}
		close(start)
		a, b := <-out, <-out
		if a.err != nil || b.err != nil {
			t.Fatalf("round %d: %v, %v", i, a.err, b.err)
		}
		if a.id != b.id || a.isNew == b.isNew {
			t.Fatalf("round %d: ids %d and %d, new %v and %v; want one id and exactly one new", i, a.id, b.id, a.isNew, b.isNew)
		}
	}
	var n int
	db.pool.QueryRow(ctx, "SELECT count(*) FROM usage_reports WHERE report_id LIKE 'race-%'").Scan(&n)
	if n != 10 {
		t.Errorf("%d reports stored, want 10", n)
	}
}
