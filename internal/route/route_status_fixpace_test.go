package route

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// Status.FixPaceReached says what claim_task would: refused with
// pace_reached once the claims reach the target (#6493).
func TestStatusFixPaceReachedMatchesClaim(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRouter(t, baseFake())
	r.Config.Pace.MaxAgents = 2
	r.Config.Pace.MinAgents = 1
	st, err := r.Status(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if st.FixPaceReached {
		t.Fatalf("no agents working: fix pace reached, target %d", st.Target)
	}
	grantWorkingAgents(t, r, 2)
	st, err = r.Status(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if !st.FixPaceReached {
		t.Errorf("2 agents at the most of 2: fix pace not reached (target %d, %s)", st.Target, st.PaceReason)
	}
	res, err := r.Claim(ctx, "acme/app", "builder-9", "#9", []string{"other/**"})
	if err != nil || res.Why != PaceReached {
		t.Errorf("claim = %+v, %v: want %s, the same answer", res, err, PaceReached)
	}
}

// grantWorkingAgents gives n agents a claim each, on files of their own.
func grantWorkingAgents(t *testing.T, r *Router, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		path := fmt.Sprintf("agentdir%d/**", i)
		if _, err := r.Leases.Grant("acme/app", fmt.Sprintf("worker-%d", i), fmt.Sprintf("#%d", 200+i), []string{path}, time.Hour, now); err != nil {
			t.Fatal(err)
		}
	}
}
