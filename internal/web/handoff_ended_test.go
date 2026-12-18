package web

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// A run that ends holding a claim, having pushed the task's branch (here
// its -2) without handing it back, gets that branch saved as the task's
// hand-off before the claim ends, and with handoff.open_pull_request on
// Mergepace opens the pull request from it; with no such branch nothing is
// saved (#6510).
func TestEndedRunBranchIsHandedBack(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		branches func(named string) []string
		age      time.Duration // the branch head's commit, from now
		opened   int
	}{
		{"pushed -2", func(n string) []string { return []string{n + "-2"} }, time.Minute, 1},
		{"nothing pushed", func(string) []string { return nil }, time.Minute, 0},
		{"an older run's branch", func(n string) []string { return []string{n} }, -time.Hour, 0},
		{"its pull request is open", func(n string) []string { return []string{n} }, time.Minute, -1},
	} {
		at := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
		host := &pullHost{t: t}
		h := &triedHandoffs{}
		srv, app := handoffOpenServer(t, host, h, true, &at)
		code, out := post(t, srv.URL+"/api/v1/next", "secret", `{"repo":"acme/app","agent":"builder-1"}`)
		if code != http.StatusOK || out["status"] != "assigned" {
			t.Fatalf("%s: next: %d %v", tc.name, code, out)
		}
		named, _ := out["branch"].(string)
		id := out["lease"].(map[string]any)["id"].(string)
		host.mu.Lock()
		host.branches, host.committed = tc.branches(named), app.Now().Add(tc.age)
		if tc.opened < 0 { // a pull request open from it already
			host.created = append(host.created, map[string]string{"head": named})
		}
		host.mu.Unlock()
		l, held, err := app.Router.Leases.Lookup(id, app.Now())
		if err != nil || !held {
			t.Fatalf("%s: lookup: %v %v", tc.name, held, err)
		}
		// As /api/v1/work/end does for its start key's claims.
		app.releaseHeldBy(context.Background(), "acme/app", l.Holder)
		if _, still, _ := app.Router.Leases.Lookup(id, app.Now()); still {
			t.Fatalf("%s: the claim wasn't given back", tc.name)
		}
		settleBackground(t, app)
		got := host.opened()
		if tc.opened < 0 {
			if len(got) != 1 {
				t.Fatalf("%s: opened %+v, want only the one already open", tc.name, got)
			}
			continue
		}
		if len(got) != tc.opened {
			t.Fatalf("%s: opened %+v", tc.name, got)
		}
		if tc.opened == 1 && got[0]["head"] != named+"-2" {
			t.Fatalf("%s: opened from %s, want %s-2", tc.name, got[0]["head"], named)
		}
	}
}
