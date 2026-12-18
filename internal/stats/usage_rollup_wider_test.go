package stats

import (
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// The wider events join the rollup without copying the whole list for
// each one: that was quadratic and allocated hundreds of GB on a busy
// repository. Allocation counts are compared instead of time, so the
// test holds under -race. Not parallel: it reads the process's
// allocation counter.
func TestUsageRollupWiderAllocatesLinearly(t *testing.T) {
	now := at(10_000)
	mk := func(n int) []Event {
		out := make([]Event, n)
		for i := range out {
			out[i] = Event{ID: int64(i + 1), Event: events.Event{
				At: now.Add(-time.Duration(n-i) * time.Second), Repo: "acme/app",
				Kind: events.Approved, PR: i%50 + 1, Detail: fmt.Sprintf("r%d", i),
			}}
		}
		return out
	}
	bytesFor := func(n int) float64 {
		wider := mk(n)
		in := UsageInputs{Wider: wider}
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		_ = UsageRollup("acme/app", nil, in, now)
		runtime.ReadMemStats(&b)
		return float64(b.TotalAlloc - a.TotalAlloc)
	}
	small, big := bytesFor(500), bytesFor(4000)
	// 8× the events may cost a little over 8× the bytes, never 64×.
	if big > small*20 {
		t.Fatalf("bytes allocated grew %.0f → %.0f for 8× the wider events: not linear", small, big)
	}
}

// The plain events given to the rollup are not changed by the wider ones.
func TestUsageRollupWiderLeavesEventsAlone(t *testing.T) {
	t.Parallel()
	now := at(100)
	evs := []Event{uev(10, events.Approved, "r", "", 1, "a"), uev(20, events.Approved, "r", "", 2, "b")}
	before := fmt.Sprint(evs)
	in := UsageInputs{Wider: []Event{uev(5, events.Approved, "r", "", 3, "c")}}
	_ = UsageRollup("acme/app", evs, in, now)
	if got := fmt.Sprint(evs); got != before {
		t.Fatalf("events changed:\n%s\n%s", before, got)
	}
}
