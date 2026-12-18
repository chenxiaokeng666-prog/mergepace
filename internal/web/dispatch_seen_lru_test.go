package web

import (
	"testing"
)

// With each of the review, task and clean-up marks full, a mark noted a
// moment ago is still known: the oldest goes instead of all of them.
func TestDispatchSeenTasksCleanupEvictOldest(t *testing.T) {
	t.Parallel()

	var q dispatchCache
	for i := 0; i < dispatchSeenMax; i++ {
		key := checkKey("acme/app", i+1)
		q.seen.put(key, reviewSeen{head: "h"})
		q.tasks.put(key, taskSeen{head: "h"})
		q.cleanup.put(key, cleanupMark{head: "h"})
	}
	recent := checkKey("acme/app", dispatchSeenMax)
	q.seen.put(checkKey("acme/app", dispatchSeenMax+1), reviewSeen{head: "new"})
	q.tasks.put(checkKey("acme/app", dispatchSeenMax+1), taskSeen{head: "new"})
	q.cleanup.put(checkKey("acme/app", dispatchSeenMax+1), cleanupMark{head: "new"})
	oldest := checkKey("acme/app", 1)
	for name, got := range map[string][3]bool{
		"seen":    {hasMark(q.seen.get(recent)), hasMark(q.seen.get(checkKey("acme/app", dispatchSeenMax+1))), hasMark(q.seen.get(oldest))},
		"tasks":   {hasMark(q.tasks.get(recent)), hasMark(q.tasks.get(checkKey("acme/app", dispatchSeenMax+1))), hasMark(q.tasks.get(oldest))},
		"cleanup": {hasMark(q.cleanup.get(recent)), hasMark(q.cleanup.get(checkKey("acme/app", dispatchSeenMax+1))), hasMark(q.cleanup.get(oldest))},
	} {
		if !got[0] || !got[1] || got[2] {
			t.Errorf("%s: recent, newest, oldest kept = %v, want true, true, false", name, got)
		}
	}
	if n := q.seen.len(); n != dispatchSeenMax {
		t.Errorf("%d reviews kept, want %d", n, dispatchSeenMax)
	}
}

func hasMark[V any](_ V, ok bool) bool { return ok }
