package web

import (
	"context"
	"errors"
	"testing"

	"github.com/mergepace/mergepace/internal/launcher"
)

// brokenByID is a RepoLaunchersByIDReader that breaks its contract: it
// always gives list, launchers that aren't ones to pause.
type brokenByID struct {
	list  []launcher.Launcher
	reads int
}

func (b *brokenByID) RepoLaunchersByID(context.Context, string, string) ([]launcher.Launcher, error) {
	b.reads++
	return b.list, nil
}

// A store that gives launchers by ID, none of them to pause (already
// paused, or of another repository), fails the pause at once rather than
// let the transfer go ahead; an empty list is done (#2355).
func TestPauseByIDFailsClosedOnBrokenStore(t *testing.T) {
	t.Parallel()
	const host, id = "github.com", "42"
	for _, tc := range []struct {
		name string
		list []launcher.Launcher
		want error
	}{
		{"none left", nil, nil},
		{"already paused", []launcher.Launcher{{ID: "l1", Repo: "acme/app", Host: host, RepoID: id, Paused: true}}, errNothingToPause},
		{"another repository", []launcher.Launcher{{ID: "l1", Repo: "acme/app", Host: host, RepoID: "43"}}, errNothingToPause},
		{"another code host", []launcher.Launcher{{ID: "l1", Repo: "acme/app", Host: "git.example.com", RepoID: id}}, errNothingToPause},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rd := &brokenByID{list: tc.list}
			var s Server
			if err := s.pauseByID(context.Background(), rd, host, id); !errors.Is(err, tc.want) {
				t.Fatalf("pauseByID: %v, want %v", err, tc.want)
			}
			if rd.reads != 1 {
				t.Fatalf("%d reads, want 1", rd.reads)
			}
		})
	}
}
