package web

import (
	"context"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/launcher"
)

// #4496: a role Your team adds is judged as the Change form judges it: a
// planner on an account no builder uses that now starts reviewers makes
// its approvals count, so it is a Needs you item; on the builders'
// account it isn't.
func TestTeamRolesLooser(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		runsAs string
		item   bool
	}{
		"its own account":       {"alice", true},
		"the builders' account": {"octo", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			app, _, db := launcherServer(t)
			db.saved["l-b"] = launcher.Launcher{ID: "l-b", Repo: "acme/app", Kind: "webhook", URL: "https://hooks.example.com/b", Role: launcher.RoleBuilder, RunsAs: "octo", Sealed: []byte("sealed")}
			db.saved["l-p"] = launcher.Launcher{ID: "l-p", Repo: "acme/app", Kind: "webhook", URL: "https://hooks.example.com/p", Role: launcher.RolePlanner, RunsAs: c.runsAs, Sealed: []byte("sealed")}
			want := db.saved["l-p"]
			want.Roles = []launcher.Role{launcher.RolePlanner, launcher.RoleReviewer}
			if problem := app.teamRoles(context.Background(), "acme/app", "carol", []launcher.Launcher{want}); problem != "" {
				t.Fatal(problem)
			}
			n := app.runsAsNeedFor("acme/app")
			if !c.item {
				if n != nil {
					t.Fatalf("an item for a change that makes nothing count: %+v", n)
				}
				return
			}
			if n == nil || !strings.Contains(n.Text, "carol changed what the planner and reviewer launcher starts, so its approvals now count.") {
				t.Fatalf("item %+v", n)
			}
		})
	}
}
