package web

import (
	"strconv"
	"testing"
	"time"
)

func cacheDone() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

// #5394: a full cache gives up the biggest organization's oldest decision,
// never another organization's.
func TestMergeCacheEvictsBiggestOrg(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	m := map[string]*mergeEntry{"small/app#1": {at: now.Add(-time.Hour), done: cacheDone()}}
	for i := 0; i < 9; i++ {
		m["big/app#"+strconv.Itoa(i)] = &mergeEntry{at: now.Add(time.Duration(i) * time.Second), done: cacheDone()}
	}
	if !makeRoom(m, 10, mergeEntryAt, mergeEntryBusy) {
		t.Fatal("no room made")
	}
	if _, ok := m["small/app#1"]; !ok {
		t.Fatal("another organization's older decision was dropped")
	}
	if _, ok := m["big/app#0"]; ok || len(m) != 9 {
		t.Fatalf("the biggest organization's oldest kept, or %d kept", len(m))
	}
}

// #5394: a decision still being read is never evicted; when all are, the
// new one is not cached.
func TestMergeCacheKeepsInFlight(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	m := map[string]*mergeEntry{
		"a/r#1": {done: make(chan struct{})},
		"a/r#2": {at: now, done: cacheDone()},
	}
	if !makeRoom(m, 2, mergeEntryAt, mergeEntryBusy) {
		t.Fatal("no room made")
	}
	if _, ok := m["a/r#1"]; !ok || len(m) != 1 {
		t.Fatalf("the in-flight decision was evicted: %v", m)
	}
	if makeRoom(m, 1, mergeEntryAt, mergeEntryBusy) || len(m) != 1 {
		t.Fatal("all in flight: room made, or one dropped")
	}
}
