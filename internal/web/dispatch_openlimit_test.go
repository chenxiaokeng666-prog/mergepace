package web

import (
	"fmt"
	"testing"
	"time"
)

// The dispatcher's facts carry the open pull request limit next_task uses,
// so no builder is started to be refused (#6418).
func TestRepoFactsCarryTheOpenLimit(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	var pulls []string
	for i := 1; i <= 60; i++ {
		pulls = append(pulls, agentPull(i, fmt.Sprintf("h%d", i), -time.Hour))
	}
	h.set(func() { h.pulls = pulls })
	f := h.facts(t)
	if f.OpenLimit.Limit == 0 || !f.OpenLimit.Reached() {
		t.Fatalf("open limit %+v with 60 agent pull requests open, want it reached", f.OpenLimit)
	}
}
