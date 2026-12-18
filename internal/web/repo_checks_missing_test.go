package web

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/route"
)

// #5606: an approved pull request with passing tests that waits only for
// agent checks nobody reported shows as checks_missing, unless an agent
// holds its task or checks were reported.
func TestStuckChecksMissing(t *testing.T) {
	t.Parallel()

	waits := "Waiting for the agent to report the checks it ran on this commit (report_checks): these rules need agent checks to pass."
	cases := map[string]struct {
		needs  string
		held   bool
		failed bool
		want   bool
	}{
		"none reported":     {needs: waits, want: true},
		"an agent holds it": {needs: waits, held: true},
		"unread":            {needs: "Mergepace can't read the checks agents reported on this commit just now, and these rules need them to pass. Try again in a minute."},
		"checks failed":     {needs: "Agent checks failed on this commit: `go vet`.", failed: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			app, _ := boardServer(t)
			now := time.Now()
			botIsAnAgent(app)
			ans := mergeAnswer{Repo: "acme/app", PR: 2, Head: "abc123", Checked: now, CI: "passing",
				Decision: mergerule.Decision{Outcome: mergerule.Outcome{Kind: mergerule.AgentMerges}, Needs: c.needs, ChecksOnly: true}}
			if c.failed {
				ans.AgentChecks = []agentCheckOut{{Name: "go vet"}}
			}
			app.keepAnswer(ans)
			app.Events.Add(events.Event{At: now.Add(-40 * time.Minute), Repo: "acme/app", Kind: events.CIPassed, PR: 2, Detail: "test"})
			if c.held {
				app.Router.Leases.Grant("acme/app", "octo/builder-a", "PR #2", []string{"x.go"}, 2*time.Hour, now.Add(-time.Minute))
			}
			got := false
			for _, p := range app.stuckPRs(t.Context(), "acme/app", func() route.Status { st, _ := app.Router.Status(t.Context(), "acme/app"); return st }(), app.Events.KeptLonger("acme/app")) {
				got = got || p.ChecksMissing
			}
			if got != c.want {
				t.Errorf("ChecksMissing = %v, want %v", got, c.want)
			}
		})
	}
}
