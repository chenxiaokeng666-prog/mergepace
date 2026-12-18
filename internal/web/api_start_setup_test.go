package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/prompts"
)

// An improver start with rule "setup" gets the setup run's text; every other
// improver start keeps the improver's (#6199).
func TestStartInfoSetupRunText(t *testing.T) {
	_, app := connectorApp(t, "write")
	made := time.Now().Add(-time.Minute)
	db := roleStarts(made)
	db.saved["l-1"] = launcher.Launcher{ID: "l-1", Repo: "acme/app", Kind: "webhook", Role: launcher.RoleBuilder,
		Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleImprover}}
	app.Launch.Store = db
	for i, c := range []struct{ rule, want string }{
		{"setup", prompts.Setup("acme/app")},
		{"improver", prompts.Improver("acme/app")},
	} {
		st := launcher.Start{ID: "s-00000000e" + string(rune('1'+i)), Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleImprover, Rule: c.rule, At: made, Result: launcher.ResultSent}
		db.mu.Lock()
		db.starts = append(db.starts, st)
		db.mu.Unlock()
		ans, err := app.startInfo(context.Background(), st, "holder-1", "octo")
		if err != nil || !strings.HasPrefix(ans.RoleText, strings.TrimRight(c.want, "\n")) {
			t.Errorf("rule %q: %v, want its own text", c.rule, err)
		}
		settleBackground(t, app)
	}
}
