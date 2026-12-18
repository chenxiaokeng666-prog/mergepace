package route

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

func TestWhyPaceReached(t *testing.T) {
	ctx := context.Background()
	f := baseFake()
	f.recent = []github.PullRequest{merged(9), merged(10), merged(12)} // slow: no new agents
	r := newRouter(t, f)
	r.Config.Pace.MinAgents = 1
	r.Leases.Grant("acme/app", "builder-1", "#99", []string{"x/**"}, time.Hour, now)
	if res, _ := r.Next(ctx, "acme/app", "builder-2"); res.Status != Wait || res.Why != PaceReached || res.Pace == nil {
		t.Errorf("next: got %+v, want wait pace_reached", res)
	}
	if res, _ := r.Claim(ctx, "acme/app", "builder-2", "fix-css", []string{"web/src/app.css"}); res.Status != Wait || res.Why != PaceReached {
		t.Errorf("claim: got %+v, want wait pace_reached", res)
	}
}

func TestAfterRefs(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"#31", []string{"#31"}},
		{"#31, #32", []string{"#31", "#32"}},
		{"each other: #4, #5", []string{"#4", "#5"}},
		{"#404 (can't read it)", []string{"#404"}},
	} {
		if got := afterRefs(c.in); !slices.Equal(got, c.want) {
			t.Errorf("afterRefs(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}
