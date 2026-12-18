package store

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agentrules"
)

// An organization's rename moves its references and its projects' to the
// new login with nothing saved again; another organization's stay (#5358).
func TestRenameOrgMovesReferences(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	p, err := db.MakeProject(ctx, appRepo.Host, appRepo.OwnerID, "fabrikam", "Mobile app", alice)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO host_owners (host, owner_id, owner_login) VALUES ('github.com', '100', 'fabrikam')`); err != nil {
		t.Fatal(err)
	}
	orgAt := RefAt("fabrikam", OrgKey("github.com", "100"))
	projAt := RefAt("fabrikam", p.ID)
	otherAt := RefAt("other", OrgKey("github.com", "555"))
	for at, level := range map[string]string{orgAt: RefLevelOrganization, projAt: RefLevelProject, otherAt: RefLevelOrganization} {
		if _, err := db.SaveReferences(ctx, level, at, []agentrules.Reference{webRef(1), webRef(2)}, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.RenameHostOrg(ctx, "github.com", "100", "fabrikam", "fabrikam-labs"); err != nil {
		t.Fatal(err)
	}
	for level, key := range map[string]string{RefLevelOrganization: OrgKey("github.com", "100"), RefLevelProject: p.ID} {
		at := RefAt("fabrikam-labs", key)
		refs, err := db.References(ctx, level, at)
		if err != nil || len(refs) != 2 || refs[0].Org != "fabrikam-labs" {
			t.Fatalf("%s after rename: %+v, %v", level, refs, err)
		}
		if old, _ := db.References(ctx, level, RefAt("fabrikam", key)); len(old) != 0 {
			t.Fatalf("%s kept %d rows under the old login", level, len(old))
		}
	}
	if refs, err := db.References(ctx, RefLevelOrganization, otherAt); err != nil || len(refs) != 2 || refs[0].Org != "other" {
		t.Fatalf("another organization's: %+v, %v", refs, err)
	}
	// What counts against the cap follows the new login.
	if held, _, err := db.ReferencesHeld(ctx, RefLevelOrganization, RefAt("fabrikam-labs", OrgKey("github.com", "100"))); err != nil || held != 0 {
		t.Fatalf("held = %d, %v", held, err)
	}
}

// A deleted project's references go, and no longer count against the
// organization's cap; its organization's and another project's stay (#5358).
func TestDeleteProjectDropsReferences(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	gone, err := db.MakeProject(ctx, appRepo.Host, appRepo.OwnerID, "fabrikam", "Gone", alice)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := db.MakeProject(ctx, appRepo.Host, appRepo.OwnerID, "fabrikam", "Kept", alice)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO host_owners (host, owner_id, owner_login) VALUES ('github.com', '100', 'fabrikam')`); err != nil {
		t.Fatal(err)
	}
	orgAt := RefAt("fabrikam", OrgKey("github.com", "100"))
	for at, level := range map[string]string{orgAt: RefLevelOrganization, RefAt("fabrikam", gone.ID): RefLevelProject, RefAt("fabrikam", kept.ID): RefLevelProject} {
		if _, err := db.SaveReferences(ctx, level, at, []agentrules.Reference{webRef(1)}, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.pool.Exec(ctx, `UPDATE agent_references SET size = 100`); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteProject(ctx, gone.ID, alice); err != nil {
		t.Fatal(err)
	}
	if refs, _ := db.References(ctx, RefLevelProject, RefAt("fabrikam", gone.ID)); len(refs) != 0 {
		t.Fatalf("deleted project kept %d references", len(refs))
	}
	if held, _, err := db.ReferencesHeld(ctx, RefLevelOrganization, orgAt); err != nil || held != 200 {
		t.Fatalf("held = %d, %v; want 200 (the organization's and the other project's)", held, err)
	}
	if refs, _ := db.References(ctx, RefLevelProject, RefAt("fabrikam", kept.ID)); len(refs) != 1 {
		t.Fatalf("other project's references: %d", len(refs))
	}
	if refs, _ := db.References(ctx, RefLevelOrganization, orgAt); len(refs) != 1 {
		t.Fatalf("organization's references: %d", len(refs))
	}
}
