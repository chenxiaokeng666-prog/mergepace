package web

import (
	"fmt"
	"testing"
)

// A re-run asked for in one organization survives another organization
// filling the cache: the full cache gives up the busiest organization's
// oldest entry, never someone else's.
func TestForgetPostedKeepsOtherOrganizationsMarks(t *testing.T) {
	t.Parallel()
	app := &Server{}
	app.forgetPosted("small/app", 7)
	for i := 0; i < checkQueued+10; i++ {
		app.forgetPosted("big/app", i)
	}
	q := app.queue()
	q.mu.Lock()
	defer q.mu.Unlock()
	if v, _ := q.force.Get(checkKey("small/app", 7)); !v {
		t.Fatal("the re-run asked for in another organization was lost")
	}
	if n := q.force.Len(); n > checkQueued {
		t.Fatal(fmt.Sprint("cache grew past its cap: ", n))
	}
	if v, _ := q.force.Get(checkKey("big/app", checkQueued+9)); !v {
		t.Fatal("the newest re-run was lost")
	}
}
