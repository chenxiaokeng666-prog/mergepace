package main

import (
	"context"
	"testing"
	"time"
)

// Claims made before a restart are there after it.
func TestClaimsSurviveRestart(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p1, leases1, _ := newPersister(t, url)
	p1.load(ctx)
	l, _ := leases1.Grant("acme/app", "octo/b1", "#13", []string{"internal/web/server.go"}, 2*time.Hour, time.Now())
	p1.save(ctx)

	p2, leases2, _ := newPersister(t, url) // the restarted server
	p2.load(ctx)
	if got, ok := leases2.Get(l.ID, time.Now()); !ok || got.Task != "#13" {
		t.Fatalf("claim lost across a restart: %+v %v", got, ok)
	}
}

// Without a successful read, a save must not erase what's saved.
func TestNoSaveBeforeLoad(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p1, leases1, _ := newPersister(t, url)
	p1.load(ctx)
	leases1.Grant("acme/app", "octo/b1", "#13", nil, 2*time.Hour, time.Now())
	p1.save(ctx)

	// This server starts while the database is unreachable, so it never
	// reads the saved claim; its save must not wipe it.
	p2, _, _ := newPersister(t, url)
	p2.db.Close()
	p2.save(ctx)

	p3, leases3, _ := newPersister(t, url)
	p3.load(ctx)
	if n := len(leases3.AllActive(time.Now())); n != 1 {
		t.Fatalf("%d claims after a server that couldn't read saved, want 1", n)
	}
}

// Claims made while the database didn't answer yet move to it once it
// does, and a second server copy sees them.
func TestEarlyClaimsMoveToTheDatabase(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p1, leases1, _ := newPersister(t, url)
	p1.serving = time.Now() // started serving before the database answered
	l, _ := leases1.Grant("acme/app", "octo/b1", "#13", nil, 2*time.Hour, time.Now())
	p1.save(ctx) // the late read
	p2, leases2, _ := newPersister(t, url)
	p2.load(ctx)
	if _, ok := leases2.Get(l.ID, time.Now()); !ok {
		t.Fatal("the early claim isn't in the database")
	}
}

// Two server copies on one database share claims at once, with no save in
// between: a claim made on one is held on the other, and a release on one
// frees it on the other.
func TestCopiesShareClaims(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	pa, leasesA, _ := newPersister(t, url)
	pb, leasesB, _ := newPersister(t, url)
	pa.load(ctx)
	pb.load(ctx)
	l, err := leasesA.Grant("acme/app", "octo/b1", "#13", []string{"a.go"}, time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := leasesB.Get(l.ID, time.Now()); !ok || got.Task != "#13" {
		t.Fatalf("copy B doesn't see copy A's claim: %+v %v", got, ok)
	}
	if err := leasesA.Release(l.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(leasesB.Active("acme/app", time.Now())); n != 0 {
		t.Fatalf("copy B still sees %d claims after copy A's release", n)
	}
}
