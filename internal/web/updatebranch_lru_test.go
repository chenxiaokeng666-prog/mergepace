package web

import (
	"fmt"
	"testing"
	"time"
)

// With the tries full of one organization's pull requests, another
// organization's try stays, so its head isn't updated again (#3508).
func TestBranchTriedEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	s := &Server{}
	s.branchTried = newBranchTried()
	s.branchTried.Put(branchTryKey("acme/app", 1, "h1"), branchTry{n: 1, done: true})
	for i := 0; i < branchTriedMax+10; i++ {
		s.branchTried.Put(branchTryKey("Big/one", i, "h"), branchTry{n: 1, next: time.Unix(int64(i), 0)})
	}
	if got, ok := s.branchTried.Get(branchTryKey("acme/app", 1, "h1")); !ok || !got.done {
		t.Fatal("another organization's try was dropped")
	}
	if _, ok := s.branchTried.Get(branchTryKey("big/one", 0, "h")); ok {
		t.Fatal("the busiest organization's oldest try was kept")
	}
	if n := s.branchTried.Len(); n != branchTriedMax {
		t.Fatalf("len = %d, want %d", n, branchTriedMax)
	}
	if got := fmt.Sprint(s.branchNoPermissionFor("acme/app", 1, "h1")); got != "false" {
		t.Fatal(got)
	}
}
