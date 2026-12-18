package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/settings"
)

// #919: a settings row is written only on the version it was read at; every
// write and delete moves the counter of changes; a row's ID is kept when
// the settings written have none.
func TestPutSettingsVersions(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	c0, err := db.SettingsChanges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st := settings.Settings{Repo: "Acme/App", Label: "ready", MinAgents: 1, MaxAgents: 3, TargetMergeHours: 1, ClaimMinutes: 45, UpdatedAt: time.Now().UTC(), Host: "github.com", RepoID: "42"}
	v1, err := db.PutSettings(ctx, st, 0)
	if err != nil || v1 != 1 {
		t.Fatalf("first write: %d %v", v1, err)
	}
	if _, err := db.PutSettings(ctx, st, 0); !errors.Is(err, ErrSettingsChanged) {
		t.Fatalf("a second first write: %v, want ErrSettingsChanged", err)
	}
	st.MaxAgents, st.Host, st.RepoID = 4, "", ""
	v2, err := db.PutSettings(ctx, st, v1)
	if err != nil || v2 != 2 {
		t.Fatalf("write on v1: %d %v", v2, err)
	}
	if _, err := db.PutSettings(ctx, st, v1); !errors.Is(err, ErrSettingsChanged) {
		t.Fatalf("write on an older version: %v", err)
	}
	row, ok, err := db.SettingsRow(ctx, "acme/app")
	if err != nil || !ok || row.Version != 2 || row.Settings.MaxAgents != 4 || row.Settings.RepoID != "42" {
		t.Fatalf("row: %+v %v %v", row, ok, err)
	}
	rows, changes, bad, err := db.LoadSettingsRows(ctx)
	if err != nil || len(bad) != 0 || rows["acme/app"].Version != 2 || changes != c0+2 {
		t.Fatalf("rows: %+v changes %d (from %d) bad %v %v", rows, changes, c0, bad, err)
	}
	if err := db.DeleteSettings(ctx, "acme/app", v1); !errors.Is(err, ErrSettingsChanged) {
		t.Fatalf("delete on an older version: %v", err)
	}
	if err := db.DeleteSettings(ctx, "acme/app", 0); !errors.Is(err, ErrSettingsChanged) {
		t.Fatalf("delete of a row never read: %v", err)
	}
	if err := db.DeleteSettings(ctx, "acme/app", v2); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := db.SettingsRow(ctx, "acme/app"); ok {
		t.Fatal("row still there")
	}
	if c, _ := db.SettingsChanges(ctx); c != c0+3 {
		t.Fatalf("changes %d, want %d", c, c0+3)
	}
}

// #919: approvals are decided under the pull request's lock (a name through
// a second key clashes), and a repository's events read on their own.
func TestApprovalRowsAndEventRows(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	a := approvals.Approval{Repo: "Acme/App", PR: 7, SHA: "abc", Agent: "octo/rev", At: now, TokenNonce: "k1"}
	if _, clash, err := db.Approvals().Add(ctx, a); err != nil || clash {
		t.Fatal(clash, err)
	}
	a.TokenNonce = "k2"
	if earlier, clash, err := db.Approvals().Add(ctx, a); err != nil || !clash || earlier.TokenNonce != "k1" {
		t.Fatalf("second key: %+v %v %v", earlier, clash, err)
	}
	if got, err := db.Approvals().For(ctx, "acme/app", 7, "abc"); err != nil || len(got) != 1 || got[0].Repo != "acme/app" {
		t.Fatalf("for: %+v %v", got, err)
	}
	if err := db.AddEvents(ctx, []events.Event{
		{At: now.Add(-time.Minute), Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/b"},
		{At: now, Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 7, Detail: "abc -"},
		{At: now, Repo: "acme/app", Kind: events.TaskSeen, Task: "#1"}, // stats only
		{At: now, Repo: "acme/other", Kind: events.ClaimGranted},
	}, now); err != nil {
		t.Fatal(err)
	}
	r, err := db.Events().Recent(ctx, "ACME/app", 10, now)
	if err != nil || len(r) != 2 || r[0].Kind != events.ReviewHandedOut || r[0].At.Location() != time.UTC {
		t.Fatalf("recent: %+v %v", r, err)
	}
	k, err := db.Events().KeptLonger(ctx, "acme/app", now)
	if err != nil || len(k) != 1 || k[0].PR != 7 {
		t.Fatalf("kept longer: %+v %v", k, err)
	}
}
