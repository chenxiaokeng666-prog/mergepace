package store

import (
	"context"
	"testing"

	"github.com/mergepace/mergepace/internal/levels"
)

func TestRecentChanges(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	ref := repoRef(appRepo)
	if list, err := db.RecentChanges(ctx, ref, 5); err != nil || len(list) != 0 {
		t.Fatalf("nothing saved: %v, %v", list, err)
	}
	// label: unset → "a" → "b"; agents: unset → 1 to 3, by someone else.
	if _, err := db.SetSetting(ctx, ref, alice, levels.Label, "a", 0, "Task label: a."); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetSetting(ctx, ref, bob, levels.Agents, levels.AgentRange{Fewest: 1, Most: 3}, 0, "Agents at the same time: 1 to 3."); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetSetting(ctx, ref, alice, levels.Label, "b", 1, "Task label: b."); err != nil {
		t.Fatal(err)
	}
	// Another level's changes don't show.
	if _, err := db.SetSetting(ctx, repoRef(webRepo), alice, levels.Label, "other", 0, ""); err != nil {
		t.Fatal(err)
	}
	list, err := db.RecentChanges(ctx, ref, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("%d changes, want 3: %+v", len(list), list)
	}
	// Newest first: the label's second change, the agents', the label's first.
	c := list[0]
	if c.Setting != levels.Label || c.Before != "a" || c.After != "b" || c.By.Login != "alice" || c.At.IsZero() || c.Summary != "Task label: b." {
		t.Errorf("newest = %+v", c)
	}
	if c := list[1]; c.Setting != levels.Agents || c.Before != nil || c.By.Login != "bob" ||
		c.After != (levels.AgentRange{Fewest: 1, Most: 3}) {
		t.Errorf("second = %+v", c)
	}
	if c := list[2]; c.Setting != levels.Label || c.Before != nil || c.After != "a" {
		t.Errorf("oldest = %+v", c)
	}
	// The cap: the newest n.
	if list, _ := db.RecentChanges(ctx, ref, 2); len(list) != 2 || list[0].After != "b" {
		t.Errorf("cap 2: %+v", list)
	}
	// A setting put back to its parent's value reads "not set" after.
	if _, err := db.UseParentValue(ctx, ref, alice, levels.Label, 2, ""); err != nil {
		t.Fatal(err)
	}
	if list, _ := db.RecentChanges(ctx, ref, 1); len(list) != 1 || list[0].Before != "b" || list[0].After != nil {
		t.Errorf("after use the parent's value: %+v", list)
	}
	// A limit of 0, or over the most, is the most.
	if list, _ := db.RecentChanges(ctx, ref, 0); len(list) != 4 {
		t.Errorf("limit 0: %d changes, want 4", len(list))
	}
}

// An organization named by its code account lists the changes kept under
// its organization's ID (orgSettingsKey), and one linked to none lists
// nothing.
func TestRecentChangesOrg(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	ref := orgRef(appRepo)
	if list, err := db.RecentChanges(ctx, ref, 5); err != nil || len(list) != 0 {
		t.Fatalf("no organization yet: %v, %v", list, err)
	}
	if _, err := db.SetSetting(ctx, ref, alice, levels.Label, "a", 0, "Task label: a."); err != nil {
		t.Fatal(err)
	}
	list, err := db.RecentChanges(ctx, ref, 5)
	if err != nil || len(list) != 1 || list[0].After != "a" {
		t.Fatalf("organization's changes = %+v, %v", list, err)
	}
}
