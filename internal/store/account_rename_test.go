package store

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agentrules"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/settings"
)

// Delete my account takes the person's login out of the audit lines that
// name them in their summary (#4758): who made an invite link someone
// withdrew or accepted (under any login their links were made with) and
// who was given a role. Lines naming someone else, even a login that
// starts like theirs, stay.
func TestDeleteAccountRenamesAuditSummaries(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	// octo is code host user 1, account 501; hubot 2, 502; octopus 3, 503.
	testIdentity(t, db, 501, "1", "octo")
	testIdentity(t, db, 502, "2", "hubot")
	testIdentity(t, db, 503, "3", "octopus")
	org := OrgKey("github.com", "100")
	if _, err := db.pool.Exec(ctx, `INSERT INTO host_owners (host, owner_id, owner_login) VALUES ('github.com', '100', 'acme')`); err != nil {
		t.Fatal(err)
	}
	owner, hubot := Who{ID: "9", Login: "owner"}, Who{ID: "2", Login: "hubot"}
	mk := func(by Who) (Invite, string) {
		t.Helper()
		inv, token, err := db.MakeInvite(ctx, levels.Org, org, GrantViewer, by, now)
		if err != nil {
			t.Fatal(err)
		}
		return inv, token
	}
	withdraw := func(by Who) {
		t.Helper()
		inv, _ := mk(by)
		if _, ok, err := db.WithdrawInvite(ctx, levels.Org, org, inv.ID, hubot, now); err != nil || !ok {
			t.Fatalf("withdraw: %v %v", ok, err)
		}
	}
	withdraw(Who{ID: "1", Login: "octo"})
	withdraw(Who{ID: "1", Login: "octo-old"}) // made before octo changed login
	withdraw(Who{ID: "3", Login: "octopus"})
	_, token := mk(Who{ID: "1", Login: "octo"})
	accept := InviteAccept{Account: 502, CodeHost: "github.com", CodeHostUserID: "2", Login: "hubot", At: now}
	if _, _, err := db.AcceptInvite(ctx, token, accept); err != nil {
		t.Fatal(err)
	}
	grant := func(account int64, uid, role string) {
		t.Helper()
		g := testGrant(org, account, uid, role, now)
		g.By = owner
		if _, err := db.AddGrant(ctx, g, GrantOwner); err != nil {
			t.Fatal(err)
		}
	}
	grant(501, "1", GrantAdmin)
	grant(501, "1", GrantMember)
	grant(503, "3", GrantAdmin)
	if _, ok, err := db.RemoveGrant(ctx, levels.Org, org, GranteeAccount, "503", owner, now, GrantOwner); err != nil || !ok {
		t.Fatalf("remove: %v %v", ok, err)
	}
	if _, err := db.pool.Exec(ctx, `UPDATE accounts SET display_name = 'octo' WHERE id = 501`); err != nil {
		t.Fatal(err)
	}

	got, err := db.DeleteAccount(ctx, Account{ID: 1, Login: "octo"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Renamed == 0 {
		t.Errorf("renamed nothing: %+v", got)
	}
	gone := DeletedAccount
	want := []string{
		"role removed: Removed octopus's Admin role. (owner)",
		"role given: Gave octopus the Admin role. (owner)",
		"role changed: Changed " + gone + "'s role from Admin to Member. (owner)",
		"role given: Gave " + gone + " the Admin role. (owner)",
		"invite accepted: Accepted an invite link from " + gone + " for the Viewer role. (hubot)",
		"invite made: Made an invite link for the Viewer role, open for 7 days. (" + gone + ")",
		"invite withdrawn: Withdrew an invite link for the Viewer role made by octopus. (hubot)",
		"invite made: Made an invite link for the Viewer role, open for 7 days. (octopus)",
		"invite withdrawn: Withdrew an invite link for the Viewer role made by " + gone + ". (hubot)",
		"invite made: Made an invite link for the Viewer role, open for 7 days. (" + gone + ")",
		"invite withdrawn: Withdrew an invite link for the Viewer role made by " + gone + ". (hubot)",
		"invite made: Made an invite link for the Viewer role, open for 7 days. (" + gone + ")",
	}
	audit := auditOf(t, db, levels.Ref{Kind: levels.Org, ID: org, Name: "acme"})
	if !slices.Equal(audit, want) {
		t.Errorf("audit:\n got %s\nwant %s", strings.Join(audit, "\n     "), strings.Join(want, "\n     "))
	}
	for _, a := range audit {
		if strings.Contains(a, "octo ") || strings.Contains(a, "octo.") || strings.Contains(a, "octo'") || strings.Contains(a, "octo-old") {
			t.Errorf("an audit line still names octo: %q", a)
		}
	}
	// Again: nothing more to do.
	if again, err := db.DeleteAccount(ctx, Account{ID: 1, Login: "octo"}); err != nil || again.Renamed != 0 {
		t.Errorf("again: %+v %v", again, err)
	}
}

// renameAuditSummary rewrites only the name in a summary that names a
// person, ignoring case, and nothing else (#4758).
func TestRenameAuditSummary(t *testing.T) {
	t.Parallel()
	names := []string{"octo", "octo-old"}
	gone := DeletedAccount
	for _, c := range []struct{ what, summary, want string }{
		{"invite withdrawn", "Withdrew an invite link for the Admin role made by OCTO.", "Withdrew an invite link for the Admin role made by " + gone + "."},
		{"invite withdrawn", "Withdrew an invite link for the Admin role made by octo-old.", "Withdrew an invite link for the Admin role made by " + gone + "."},
		{"invite accepted", "Accepted an invite link from octo for the Viewer role.", "Accepted an invite link from " + gone + " for the Viewer role."},
		{"role given", "Gave octo the Member role.", "Gave " + gone + " the Member role."},
		{"role removed", "Removed octo's Member role.", "Removed " + gone + "'s Member role."},
		{"role changed", "Changed octo's role from Viewer to Admin.", "Changed " + gone + "'s role from Viewer to Admin."},
		// Someone else, or not a summary that names a person.
		{"role given", "Gave octopus the Member role.", ""},
		{"invite accepted", "Accepted an invite link from hubot for the Viewer role.", ""},
		{"invite withdrawn", "Withdrew an invite link for the Admin role: whoever made it deleted their account.", ""},
		{"project made", "Made project octo.", ""},
		{"role given", "Gave group octo the Member role.", ""},
	} {
		got, changed := renameAuditSummary(c.what, c.summary, names)
		if want := c.want; want == "" {
			if changed || got != c.summary {
				t.Errorf("%s %q: changed to %q, want unchanged", c.what, c.summary, got)
			}
		} else if !changed || got != want {
			t.Errorf("%s %q: %q %v, want %q", c.what, c.summary, got, changed, want)
		}
	}
}

// Deleting an account clears who added each reference, in the table and in
// the saved settings; the references and others' adders stay.
func TestDeleteAccountClearsReferenceAdder(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	mine, theirs := webRef(1), webRef(2)
	mine.AddedBy, theirs.AddedBy = "1", "2"
	st := settings.Settings{Repo: "acme/app", Label: "ready", MinAgents: 1, MaxAgents: 3, TargetMergeHours: 1, ClaimMinutes: 45,
		UpdatedAt: now, UpdatedBy: "someone", AgentReferences: []agentrules.Reference{mine, theirs}}
	if _, err := db.PutSettings(ctx, st, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveReferences(ctx, RefLevelRepository, "acme/app", st.AgentReferences, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DeleteAccount(ctx, Account{ID: 1, Login: "octo"}); err != nil {
		t.Fatal(err)
	}
	rows, err := db.References(ctx, RefLevelRepository, "acme/app")
	if err != nil || len(rows) != 2 || rows[0].AddedBy != "" || rows[1].AddedBy != "2" {
		t.Errorf("table: %+v, %v", rows, err)
	}
	sets, _, err := db.LoadSettings(ctx)
	if err != nil || len(sets) != 1 || len(sets[0].AgentReferences) != 2 ||
		sets[0].AgentReferences[0].AddedBy != "" || sets[0].AgentReferences[0].Address != mine.Address || sets[0].AgentReferences[1].AddedBy != "2" {
		t.Errorf("settings: %+v, %v", sets, err)
	}
}

// Deleting an account replaces the login in a reference's push_by; another
// login's stays (#5443).
func TestDeleteAccountRenamesPushBy(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := db.SaveReferences(ctx, RefLevelRepository, "acme/app", []agentrules.Reference{webRef(1), webRef(2)}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `UPDATE agent_references SET push_by = CASE WHEN id = (SELECT min(id) FROM agent_references) THEN 'Octo' ELSE 'hubot' END`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DeleteAccount(ctx, Account{ID: 1, Login: "octo"}); err != nil {
		t.Fatal(err)
	}
	var got []string
	rows, err := db.pool.Query(ctx, `SELECT push_by FROM agent_references ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	if strings.Join(got, ",") != DeletedAccount+",hubot" {
		t.Errorf("push_by = %v, want [%s hubot]", got, DeletedAccount)
	}
}
