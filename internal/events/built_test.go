package events

import (
	"testing"
	"testing/synctest"
	"time"
)

// KeptLonger and Recent keep their last answer while the lists behind it
// stay the same: each call still gets its own copy, and an event added,
// a rename or a new read of the database shows at once.
func TestBuiltAnswerKeptAndCopied(t *testing.T) {
	t.Parallel()
	var l Log
	at := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	l.Add(Event{At: at, Repo: "acme/app", Kind: ReviewHandedOut, PR: 7, Agent: "octo", Detail: "abc s-1"})
	l.Add(Event{At: at.Add(time.Second), Repo: "acme/app", Kind: Approved, PR: 7, Agent: "octo", Detail: "abc"})

	first := l.KeptLonger("acme/app")
	if len(first) != 2 || first[0].Kind != Approved {
		t.Fatalf("first: %+v", first)
	}
	first[0].Kind = "changed by the caller"
	again := l.KeptLonger("ACME/app")
	if len(again) != 2 || again[0].Kind != Approved {
		t.Fatalf("a caller's change reached the next answer: %+v", again)
	}

	recent := l.Recent("acme/app", 10)
	recent[0].PR = 99
	if got := l.Recent("acme/app", 10); len(got) != 2 || got[0].PR != 7 {
		t.Fatalf("recent after a caller's change: %+v", got)
	}
	if got := l.Recent("acme/app", 1); len(got) != 1 {
		t.Fatalf("recent with another n: %+v", got)
	}

	l.Add(Event{At: at.Add(2 * time.Second), Repo: "acme/app", Kind: ReviewHandedOut, PR: 8, Agent: "octo", Detail: "def s-2"})
	if got := l.KeptLonger("acme/app"); len(got) != 3 || got[0].PR != 8 {
		t.Fatalf("new event missing: %+v", got)
	}
	if got := l.Recent("acme/app", 10); len(got) != 3 || got[0].PR != 8 {
		t.Fatalf("new event missing from recent: %+v", got)
	}

	l.RenameAgent([]string{ReviewHandedOut, Approved}, "octo", "ghost")
	for _, e := range l.KeptLonger("acme/app") {
		if e.Agent != "ghost" {
			t.Fatalf("rename missing: %+v", e)
		}
	}
	for _, e := range l.Recent("acme/app", 10) {
		if e.Agent != "ghost" {
			t.Fatalf("rename missing from recent: %+v", e)
		}
	}
}

// With a database, a new read of the shared events shows at once.
func TestBuiltAnswerFollowsSharedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		var l Log
		hand := Event{Repo: "acme/app", Kind: ReviewHandedOut, PR: 7, Detail: "abc -", At: now.Add(-10 * time.Second)}
		f := &fakeShared{recent: []Event{hand}, longer: []Event{hand}}
		l.UseBackend(f)
		if !l.SharedKnown("acme/app") {
			t.Fatal("first reads: unknown")
		}
		if kl := l.KeptLonger("acme/app"); len(kl) != 1 || kl[0] != hand {
			t.Fatalf("kept longer: %+v", kl)
		}
		settle(t, &l)
		// A newer read with another copy's event replaces the kept answer.
		other := Event{Repo: "acme/app", Kind: ReviewHandedOut, PR: 9, Detail: "fff -", At: now.Add(-5 * time.Second)}
		l.mu.Lock()
		r := l.shared["lacme/app"]
		r.list = []Event{other, hand}
		l.mu.Unlock()
		if kl := l.KeptLonger("acme/app"); len(kl) != 2 || kl[0].PR != 9 {
			t.Fatalf("after a new read: %+v", kl)
		}
	})
}

// What's kept stays bounded.
func TestBuiltAnswerBounded(t *testing.T) {
	t.Parallel()
	var l Log
	at := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	for i := range builtKeepMost + 10 {
		repo := "acme/r" + string(rune('a'+i%26)) + time.Duration(i).String()
		l.Add(Event{At: at, Repo: repo, Kind: Approved, PR: i, Detail: "abc"})
		l.KeptLonger(repo)
	}
	l.mu.Lock()
	n := len(l.built)
	l.mu.Unlock()
	if n > builtKeepMost {
		t.Fatalf("%d answers kept, over %d", n, builtKeepMost)
	}
}
