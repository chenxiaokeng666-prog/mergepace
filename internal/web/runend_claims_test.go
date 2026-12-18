package web

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/usage"
)

// A start's final usage report releases the claims made under its start ID
// at once (#6499); a snapshot, another start's claim and a claim without a
// start ID are left alone. The page and the report never read the git host.
func TestFinalUsageReportReleasesItsClaims(t *testing.T) {
	t.Parallel()

	app, now := handoutApp(t)
	app.Usage = &fakeUsage{ids: map[string]bool{}}
	app.Router.Now = app.Now
	ctx := context.Background()
	grant := func(agent, task string) {
		t.Helper()
		if _, err := app.Router.Leases.Grant("acme/app", agent, task, []string{"x/" + task}, 2*time.Hour, *now); err != nil {
			t.Fatal(err)
		}
	}
	grant("octo/builder-s-00000000a1", "#12")
	grant("octo/builder-s-00000000b2", "#13")
	grant("octo/builder-x", "#14")
	held := func() int { return len(app.Router.Leases.Active("acme/app", *now)) }
	report := func(id, kind string) {
		t.Helper()
		rep := usage.Report{Repo: "acme/app", ReportID: id, Kind: kind, StartID: "s-00000000a1"}
		if code, out := app.takeUsage(ctx, rep, usageFrom{login: "octo", start: "s-00000000a1"}, *now); code >= 400 {
			t.Fatalf("report %s: %d %s", id, code, out)
		}
	}
	report("r1", "snapshot")
	if n := held(); n != 3 {
		t.Fatalf("after a snapshot %d claims, want 3", n)
	}
	report("r2", "final")
	if n := held(); n != 2 {
		t.Fatalf("after the final report %d claims, want the other start's and the unnamed one", n)
	}
}
