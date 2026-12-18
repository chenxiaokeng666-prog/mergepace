package web

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// The dispatcher names the pull request whose tests passed longest ago
// first (#627): ciPassedAt gives each one the newest ci_passed time.
func TestCIPassedAtNewestPerPR(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	evs := []events.Event{ // newest first
		{At: t0.Add(3 * time.Minute), Kind: events.CIPassed, PR: 7},
		{At: t0.Add(2 * time.Minute), Kind: events.CIFailed, PR: 8},
		{At: t0.Add(time.Minute), Kind: events.CIPassed, PR: 8},
		{At: t0, Kind: events.CIPassed, PR: 7},
		{At: t0, Kind: events.CIPassed}, // no pull request
	}
	got := ciPassedAt(evs)
	if len(got) != 2 {
		t.Fatalf("got %d pull requests, want 2: %v", len(got), got)
	}
	if !got[7].Equal(t0.Add(3 * time.Minute)) {
		t.Errorf("#7 = %v, want its newest pass", got[7])
	}
	if !got[8].Equal(t0.Add(time.Minute)) {
		t.Errorf("#8 = %v, want %v", got[8], t0.Add(time.Minute))
	}
	if _, ok := got[9]; ok {
		t.Error("#9 has no event and must be missing (not known)")
	}
}
