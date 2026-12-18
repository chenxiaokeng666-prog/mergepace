package route

import (
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

// Status.AgentPulls (what the dispatcher and the Status page hold new work
// by) leaves out the pull request set aside for a person, as next_task's
// own check does (#6515): one set aside and one ordinary pull request
// are open, so one counts.
func TestStatusAgentPullsLeaveOutSetAside(t *testing.T) {
	t.Parallel()
	f := &fake{
		issues: []github.Issue{
			{Number: 40, Title: "One", Body: "Paths: a/x.go", CreatedAt: now.Add(-2 * time.Minute)},
			{Number: 41, Title: "Two", Body: "Paths: b/x.go", CreatedAt: now.Add(-time.Minute)},
		},
		open: []github.PullRequest{
			samePull(100, "claude/40-a", "claude[bot]", 40),
			samePull(101, "claude/41-b", "claude[bot]", 41),
		},
		files:  map[int][]string{100: {"a/x.go"}, 101: {"b/x.go"}},
		recent: []github.PullRequest{merged(1), merged(1.5), merged(2)},
	}
	r := newRouter(t, f)
	r.Config.Pace.MinAgents, r.Config.Pace.MaxAgents = 1, 1
	r.Holds = holdsFake{lim: TaskLimits{ReviewRounds: 3}, rounds: map[string]int{"#40": 3}}
	st, err := r.Status(t.Context(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if st.AgentPulls != 1 || len(st.SetAsidePulls) != 1 || st.SetAsidePulls[0] != 100 {
		t.Fatalf("status AgentPulls %d, SetAsidePulls %v: want 1 and [100]", st.AgentPulls, st.SetAsidePulls)
	}
	if o := st.OpenPulls(); o.Open != 1 || !strings.Contains(o.Hold(), "#100") {
		t.Fatalf("open limit %+v: want 1 open, #100 named", o)
	}
}
