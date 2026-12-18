package web

import (
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
)

// A full ended-answers, tiers or agents cache drops only its oldest entry
// to make room: it never starts again from empty.
func TestHubCachesEvictOldestFirst(t *testing.T) {
	t.Parallel()

	var h workHub
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	for i := range waitersMax {
		h.endedAnswerLRU().Put(fmt.Sprintf("s-%d", i), now)
	}
	h.endedAnswerLRU().Put("s-new", now)
	if h.endedAnswers.Len() != waitersMax || !h.endedAnswer("s-new", now) || h.endedAnswer("s-0", now) || !h.endedAnswer("s-1", now) {
		t.Fatalf("ended answers: %d entries, oldest kept or newest lost", h.endedAnswers.Len())
	}

	for i := range ackedMax {
		h.noteAgents(fmt.Sprintf("n%d", i), agentsSeparate)
	}
	h.noteAgents("n0", agentsSame) // known nonce: refreshed, nothing dropped
	h.noteAgents("new", agentsSeparate)
	if h.agents.Len() != ackedMax {
		t.Fatalf("agents: %d entries, want %d", h.agents.Len(), ackedMax)
	}
	if v, _ := h.agents.Get("n0"); v != agentsSame {
		t.Errorf("a refreshed nonce was dropped: %q", v)
	}
	if _, ok := h.agents.Get("n1"); ok {
		t.Error("the oldest nonce was kept")
	}
	if _, ok := h.agents.Get("n2"); !ok {
		t.Error("another entry was dropped too")
	}

	var ts tierSaves
	for i := range ackedMax {
		ts.done(fmt.Sprintf("n%d", i), "standard", "a/b", now, true)
	}
	ts.done("new", "standard", "a/b", now, true)
	if ts.m.Len() != ackedMax || !ts.due("n0", "standard", "a/b", now) || ts.due("n1", "standard", "a/b", now) {
		t.Fatalf("tier saves: %d entries; oldest kept or next lost", ts.m.Len())
	}

	for i := range ackedMax {
		h.noteTier(&waiter{key: agenttoken.Claims{Nonce: fmt.Sprintf("n%d", i)}, tiers: map[string]bool{"standard": true}})
	}
	h.noteTier(&waiter{key: agenttoken.Claims{Nonce: "new"}, tiers: map[string]bool{"strong": true}})
	h.mu.Unlock()
	defer h.mu.Lock() // the deferred Unlock above runs last
	if h.keyTier("n0") != "" || h.keyTier("n1") != "standard" || h.keyTier("new") != "strong" {
		t.Fatal("tiers didn't drop exactly the oldest")
	}
}
