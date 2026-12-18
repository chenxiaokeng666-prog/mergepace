package web

import (
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// With Server.asked full, a can_merge answer recorded a moment ago is not
// recorded again: the oldest goes, not everything.
func TestAskedEvictsInsteadOfEmptying(t *testing.T) {
	t.Parallel()
	s := &Server{Events: &events.Log{}, Now: time.Now}
	ans := mergeAnswer{Repo: "acme/app", PR: 1}
	s.noteCanMerge(ans, "octo/a", "")
	s.mu.Lock()
	for i := 0; i < askedMax; i++ {
		s.asked.Put(fmt.Sprintf("other/x#%d|api:a", i), "yes")
	}
	s.mu.Unlock()
	before := len(canMergeEvents(s))
	s.noteCanMerge(ans, "octo/a", "")
	if got := len(canMergeEvents(s)); got != before {
		t.Fatalf("a full cache recorded the same answer again: %d events, want %d", got, before)
	}
}

// With Server.requires full, a repository's answer is still known.
func TestRequiresEvictsInsteadOfEmptying(t *testing.T) {
	t.Parallel()
	s := &Server{Now: time.Now}
	s.keepRequire("acme/app", requireEntry{state: "yes", at: time.Now()})
	for i := 0; i < requiresMax; i++ {
		s.keepRequire(fmt.Sprintf("other/r%d", i), requireEntry{state: "no", at: time.Now()})
	}
	s.mu.Lock()
	n := 0
	s.requires.Range(func(string, requireEntry) bool { n++; return true })
	_, ok := s.requires.Get("other/r0")
	s.mu.Unlock()
	if n != requiresMax || ok {
		t.Fatalf("%d kept (want %d), oldest still there: %v", n, requiresMax, ok)
	}
}
