package settings

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

func TestResetKeeping(t *testing.T) {
	base := config.Default()
	changes := 0
	s := &Store{Base: base, Changed: func() { changes++ }}
	at := time.Date(2026, 11, 6, 10, 0, 0, 0, time.UTC)
	keepPause := func(old Settings) (Settings, bool) {
		if !old.StartsPaused {
			return Settings{}, false
		}
		st := From("acme/app", base)
		st.StartsPaused = true
		return st, true
	}

	// Nothing saved: keep isn't asked and nothing changes.
	if err := s.ResetKeeping("acme/app", at, func(Settings) (Settings, bool) {
		t.Fatal("keep called with nothing saved")
		return Settings{}, false
	}); err != nil || changes != 0 {
		t.Fatalf("nothing saved: %v, %d changes", err, changes)
	}

	// Paused: the other settings go back to the defaults, the pause stays.
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.MaxAgents, st.StartsPaused = 7, true }); err != nil {
		t.Fatal(err)
	}
	if err := s.ResetKeeping("acme/app", at, keepPause); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.Get("acme/app"); !ok || !got.StartsPaused || got.MaxAgents != base.Pace.MaxAgents {
		t.Fatalf("after reset %+v (saved %v), want the defaults, still paused", got, ok)
	}

	// Not paused: the saved settings are cleared.
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.MaxAgents, st.StartsPaused = 7, false }); err != nil {
		t.Fatal(err)
	}
	n := changes
	if err := s.ResetKeeping("acme/app", at, keepPause); err != nil || changes != n+1 {
		t.Fatalf("clear: %v, %d changes", err, changes-n)
	}
	if _, ok := s.Get("acme/app"); ok {
		t.Fatal("settings kept with nothing to keep")
	}

	// Settings that don't validate are refused and nothing is changed.
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.StartsPaused = true }); err != nil {
		t.Fatal(err)
	}
	if err := s.ResetKeeping("acme/app", at, func(old Settings) (Settings, bool) {
		old.DailyStarts = -5
		return old, true
	}); err == nil {
		t.Fatal("invalid settings were saved")
	}
	if got, _ := s.Get("acme/app"); !got.StartsPaused || got.DailyStarts == -5 {
		t.Fatalf("after a refused reset %+v", got)
	}
}

// Reset keeps a saved pause of everything: clearing settings never
// quietly resumes. The other settings go back to the defaults.
func TestResetKeepsPause(t *testing.T) {
	base := config.Default()
	s := &Store{Base: base}
	at := time.Date(2026, 11, 8, 10, 0, 0, 0, time.UTC)
	pause := &Pause{By: "octo", Since: at.Add(-time.Hour)}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.MaxAgents, st.Paused = 7, pause }); err != nil {
		t.Fatal(err)
	}
	if err := s.Reset("acme/app", at); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Get("acme/app")
	if !ok || got.Paused == nil || got.Paused.By != "octo" || !got.Paused.Since.Equal(pause.Since) || got.MaxAgents != base.Pace.MaxAgents {
		t.Fatalf("after reset %+v (saved %v), want the defaults, still paused by octo", got, ok)
	}
}

// Set keeps the saved StartsPaused: a copy read before a pause-all (as
// the merge rules page reads with For, then saves with Set) can't undo
// the pause, and one read before a resume can't pause again.
func TestSetKeepsStartsPaused(t *testing.T) {
	s := &Store{Base: config.Default()}

	old := s.For("acme/app") // read before the pause, nothing saved yet
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.StartsPaused = true }); err != nil {
		t.Fatal(err)
	}
	old.MaxAgents = 7
	if err := s.Set(old); err != nil {
		t.Fatal(err)
	}
	if got := s.For("acme/app"); !got.StartsPaused || got.MaxAgents != 7 {
		t.Fatalf("after Set of a copy read before the pause: %+v, want paused with MaxAgents 7", got)
	}

	stale := s.For("acme/app") // read while paused
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.StartsPaused = false }); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(stale); err != nil {
		t.Fatal(err)
	}
	if s.For("acme/app").StartsPaused {
		t.Fatal("Set of a copy read before the resume paused starts again")
	}
}
