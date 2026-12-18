package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// #1753: a repository's issue templates are kept across restarts, one row
// per repository, and an older read never replaces a newer one.
func TestIssueTemplates(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	if _, ok, err := db.IssueTemplatesOf(ctx, "acme/app"); err != nil || ok {
		t.Fatalf("never read: ok %v err %v", ok, err)
	}
	at := time.Date(2026, 11, 22, 7, 0, 0, 123456789, time.UTC)
	first := IssueTemplates{Repo: "Acme/App", Branch: "main", Commit: "c1", Seen: at,
		Templates: []IssueTemplate{{Name: "Bug report", File: ".github/ISSUE_TEMPLATE/bug.md", Labels: []string{"bug", "agent-ready"}}}}
	if saved, err := db.SaveIssueTemplates(ctx, first); err != nil || !saved {
		t.Fatalf("save: %v %v", saved, err)
	}
	got, ok, err := db.IssueTemplatesOf(ctx, "ACME/app")
	first.Seen = at.Truncate(time.Microsecond)
	if err != nil || !ok || !reflect.DeepEqual(got, first) {
		t.Fatalf("read back %+v %v %v", got, ok, err)
	}

	// An older read finishing last is dropped; a newer one replaces it,
	// none left included.
	if saved, err := db.SaveIssueTemplates(ctx, IssueTemplates{Repo: "acme/app", Commit: "c0", Seen: at.Add(-time.Minute)}); err != nil || saved {
		t.Fatalf("older: %v %v", saved, err)
	}
	if got, _, _ := db.IssueTemplatesOf(ctx, "acme/app"); got.Commit != "c1" {
		t.Fatalf("older replaced it: %+v", got)
	}
	if saved, err := db.SaveIssueTemplates(ctx, IssueTemplates{Repo: "acme/app", Branch: "main", Commit: "c2", Seen: at.Add(time.Minute)}); err != nil || !saved {
		t.Fatalf("newer: %v %v", saved, err)
	}
	got, _, _ = db.IssueTemplatesOf(ctx, "acme/app")
	if got.Commit != "c2" || got.Repo != "acme/app" || len(got.Templates) != 0 || got.Templates == nil {
		t.Fatalf("newer: %+v", got)
	}
}
