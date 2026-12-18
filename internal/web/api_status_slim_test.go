package web

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/route"
)

// A claim whose files are exactly a pull request's in_flight files names that
// entry instead of listing them again (#3143).
func TestStatusLeasesDoNotRepeatInFlightPaths(t *testing.T) {
	t.Parallel()
	now := time.Now()
	st := route.Status{
		InFlight: []route.InFlight{{Source: "PR #9", Paths: []string{"web/**", "api/x.go"}}},
		Leases: []lease.Lease{
			{Repo: "acme/app", Agent: "b1", Task: "#5", Paths: []string{"api/x.go", "web/**"}, Granted: now, Expires: now},
			{Repo: "acme/app", Agent: "b2", Task: "#6", Paths: []string{"api/x.go"}, Granted: now, Expires: now},
		},
	}
	v := statusWithoutIDs(st)
	if len(v.Leases) != 2 {
		t.Fatalf("leases: %+v", v.Leases)
	}
	if a := v.Leases[0]; a.Paths != nil || a.SamePaths != "PR #9" {
		t.Fatalf("same files: %+v, want no paths and same_paths_as PR #9", a)
	}
	if b := v.Leases[1]; len(b.Paths) != 1 || b.SamePaths != "" {
		t.Fatalf("other files: %+v, want its own paths", b)
	}
	if len(v.InFlight) != 1 || len(v.InFlight[0].Paths) != 2 {
		t.Fatalf("in_flight changed: %+v", v.InFlight)
	}
}

// settings_from lists only the settings that don't come from the server's own
// value: with nothing set below the server, it is empty (#3143).
func TestSettingsFromLeavesOutServerValues(t *testing.T) {
	t.Parallel()
	_, app, _, fl, _ := levelsSite(t)
	ctx := context.Background()
	for name, f := range app.settingsFrom(ctx, "acme/app") {
		if f.From.Level == "server" && f.LockedBy == nil && len(f.Floors) == 0 {
			t.Errorf("%s is listed but comes from the server unlocked", name)
		}
	}
	fl.set(&fl.repo, levelsRepo, levels.Instructions, levels.Entry{Value: "repo way"})
	app.LevelsChanged()
	got := app.settingsFrom(ctx, "acme/app")[string(levels.Instructions)]
	if got.From.Level != "repo" {
		t.Fatalf("instructions: %+v, want the repository's", got)
	}
}
