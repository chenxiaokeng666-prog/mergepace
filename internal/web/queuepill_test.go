package web

import (
	"testing"

	"github.com/mergepace/mergepace/internal/route"
)

// #5856: an Up next task over the size limit gets the pill "Over the size
// limit"; one under it, or with the limit off, gets none.
func TestQueueRowsOverLimitPill(t *testing.T) {
	t.Parallel()
	d := liveData{Repo: "acme/app",
		Queue:     []route.Queued{{Task: route.Task{Ref: "#5", Title: "API"}}},
		Estimates: []*route.Estimate{{Median: 120000, Sentence: "about 120k tokens"}}}
	for limit, want := range map[int64]string{0: "", 200000: "", 100000: "Over the size limit"} {
		d.BiggestTask = limit
		rows := d.QueueRows()
		got := ""
		if len(rows) == 1 && rows[0].Pill != nil {
			got = rows[0].Pill.Text
		}
		if got != want {
			t.Errorf("limit %d: pill %q, want %q", limit, got, want)
		}
	}
}
