package auth

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Ended keeps each sign-out under the ID's hash, so an entry has the same
// small size however long the ID is.
func TestEndedKeysByHash(t *testing.T) {
	t.Parallel()
	var e Ended
	now := time.Now()
	long := strings.Repeat("x", 1<<20)
	e.Add(long, now)
	if len(e.at) != 1 {
		t.Fatalf("%d remembered, want 1", len(e.at))
	}
	for k := range e.at {
		if k != hashID(long) || len(k) != 64 {
			t.Fatalf("kept under a key of %d bytes, want the ID's 64-character hash", len(k))
		}
	}
	if !e.Has(long, now) || e.Has(hashID(long), now) {
		t.Fatal("Has doesn't look the sign-out up by the session ID")
	}
}

// Sign-outs are forgotten after EndedFor, and past endedMax the oldest
// goes first; signing the same ID out again counts from the new time.
func TestEndedExpiresAndDropsOldest(t *testing.T) {
	t.Parallel()
	var e Ended
	now := time.Now()
	e.Add("a", now)
	e.Add("b", now.Add(time.Second))
	later := now.Add(EndedFor)
	if e.Has("a", later) || !e.Has("b", later) {
		t.Fatal("a sign-out isn't forgotten after EndedFor")
	}
	e.Add("c", later)
	if len(e.at) != 2 || e.order.Len() != 2 {
		t.Fatalf("%d remembered (%d in order), want the expired one dropped", len(e.at), e.order.Len())
	}

	e.Add("b", later) // again: now the newest
	for i := 0; i < endedMax-2; i++ {
		e.Add(fmt.Sprint("x", i), later)
	}
	if len(e.at) != endedMax || e.order.Len() != endedMax {
		t.Fatalf("%d remembered (%d in order), want %d", len(e.at), e.order.Len(), endedMax)
	}
	e.Add("full", later)
	if len(e.at) != endedMax || e.order.Len() != endedMax {
		t.Fatalf("%d remembered (%d in order), want at most %d", len(e.at), e.order.Len(), endedMax)
	}
	if e.Has("c", later) || !e.Has("b", later) || !e.Has("full", later) {
		t.Fatal("when full, the oldest sign-out isn't the one dropped")
	}
}
