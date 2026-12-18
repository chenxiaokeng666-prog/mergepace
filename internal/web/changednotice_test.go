package web

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/store"
)

// A notice on the changed channel makes the settings cache read the
// version counter at once; losing the listener brings the short interval
// back (#3510).
func TestChangedNotifiedWakesSettings(t *testing.T) {
	t.Parallel()
	s := &Server{}
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	reads := 0
	read := func() (int64, error) { reads++; return 1, nil }
	s.ChangedListening()
	s.levels.cache.Check(now, read, nil)
	s.levels.cache.Check(now.Add(time.Second), read, nil)
	if reads != 1 {
		t.Fatalf("reads = %d, want 1 (backstop only)", reads)
	}
	s.ChangedNotified("something else") // unknown: ignored
	s.levels.cache.Check(now.Add(2*time.Second), read, nil)
	if reads != 1 {
		t.Fatalf("reads = %d after an unknown notice, want 1", reads)
	}
	s.ChangedNotified(store.ChangedSettings)
	s.levels.cache.Check(now.Add(3*time.Second), read, nil)
	if reads != 2 {
		t.Fatalf("reads = %d after a settings notice, want 2", reads)
	}
	s.ChangedLost()
	s.levels.cache.Check(now.Add(3*time.Second+levels.CheckEvery), read, nil)
	if reads != 3 { // read again after CheckEvery
		t.Fatalf("reads = %d without notices, want 4", reads)
	}
}
