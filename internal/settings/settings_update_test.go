package settings

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

// StartsPaused is off by default, kept through JSON (how settings are
// saved) and Restore, and left out of the JSON while off.
func TestStartsPausedDefaultAndRoundTrip(t *testing.T) {
	base := config.Default()
	if From("acme/app", base).StartsPaused {
		t.Fatal("starts are paused by default")
	}
	at := time.Date(2026, 11, 6, 10, 0, 0, 0, time.UTC)
	st := good("acme/app", at)
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), "starts_paused") {
		t.Fatalf("off is saved: %s", b)
	}
	st.StartsPaused = true
	b, _ = json.Marshal(st)
	var back Settings
	if err := json.Unmarshal(b, &back); err != nil || !back.StartsPaused {
		t.Fatalf("read back %+v (%v) from %s", back, err, b)
	}
	s := &Store{Base: base}
	if n, _ := s.Restore([]Settings{back}); n != 1 || !s.For("acme/app").StartsPaused {
		t.Fatalf("restored %d, paused %v", n, s.For("acme/app").StartsPaused)
	}
}

func TestUpdate(t *testing.T) {
	base := config.Default()
	changes := 0
	s := &Store{Base: base, Changed: func() { changes++ }}
	at := time.Date(2026, 11, 6, 10, 0, 0, 0, time.UTC)

	// No change on a repository without settings saves nothing.
	before, after, err := s.Update("acme/app", func(st *Settings) { st.UpdatedBy = "someone" })
	if err != nil || changes != 0 || before.DailyStarts != after.DailyStarts {
		t.Fatalf("no change: %v, %d changes", err, changes)
	}
	if _, ok := s.Get("acme/app"); ok {
		t.Fatal("saved settings for a change that changed nothing")
	}

	// The budget: 1 to MaxDailyStarts, or 0 for the server's.
	for _, n := range []int{-1, MaxDailyStarts + 1} {
		if _, _, err := s.Update("acme/app", func(st *Settings) { st.DailyStarts = n }); err == nil {
			t.Fatalf("%d starts a day was saved", n)
		}
	}
	if _, ok := s.Get("acme/app"); ok || changes != 0 {
		t.Fatal("a refused change was saved")
	}
	before, after, err = s.Update("acme/app", func(st *Settings) { st.DailyStarts, st.UpdatedAt = 80, at })
	if err != nil || before.DailyStarts != 24 || after.DailyStarts != 80 || changes != 1 {
		t.Fatalf("80: %v, %d → %d, %d changes", err, before.DailyStarts, after.DailyStarts, changes)
	}
	if got := s.Config("acme/app").Pace.DailyStarts; got != 80 {
		t.Fatalf("in force %d, want 80", got)
	}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.DailyStarts = 0 }); err != nil || s.Config("acme/app").Pace.DailyStarts != 24 {
		t.Fatalf("0 keeps the server's: %v, %d", err, s.Config("acme/app").Pace.DailyStarts)
	}

	// Pausing keeps everything else saved.
	if err := s.Set(func() Settings { st := s.For("acme/app"); st.MaxAgents = 7; return st }()); err != nil {
		t.Fatal(err)
	}
	if _, after, err = s.Update("acme/app", func(st *Settings) { st.StartsPaused = true }); err != nil || !after.StartsPaused || after.MaxAgents != 7 {
		t.Fatalf("pause: %v, %+v", err, after)
	}
	if got, _ := s.Get("acme/app"); !got.StartsPaused || got.MaxAgents != 7 {
		t.Fatalf("saved %+v", got)
	}
}

// With CurrentID set and nothing saved, an edit that changes nothing
// writes no row: the ID Update records isn't a change of its own, so the
// repository keeps following the server's settings.
func TestUpdateNoChangeWithIDSavesNothing(t *testing.T) {
	changes := 0
	s := &Store{Base: config.Default(), CurrentID: ids{"acme/app": "42"}.current, Changed: func() { changes++ }}
	v := s.Version()
	before, after, err := s.Update("acme/app", func(st *Settings) { st.UpdatedBy = "someone" })
	if err != nil || changes != 0 || after.RepoID != "" || before.DailyStarts != after.DailyStarts {
		t.Fatalf("no change: %+v, %v, %d changes", after, err, changes)
	}
	if _, ok := s.Get("acme/app"); ok || s.Version() != v {
		t.Fatal("saved settings for a change that changed nothing")
	}
	// A real change is still saved, with the ID.
	if _, after, err = s.Update("acme/app", func(st *Settings) { st.MaxAgents = 6 }); err != nil || after.RepoID != "42" {
		t.Fatalf("change: %+v, %v", after, err)
	}
	if got, ok := s.Get("acme/app"); !ok || got.MaxAgents != 6 || got.RepoID != "42" || changes != 1 {
		t.Fatalf("saved %+v, %v, %d changes", got, ok, changes)
	}
}

// A pause alone is saved even when another saved field no longer passes
// the checks; anything more (or a resume) is still checked.
func TestUpdatePauseSkipsChecks(t *testing.T) {
	s := &Store{Base: config.Default()}
	// Valid on its own, but its task label is the server's strong label
	// (inherited): a clash only ValidateWith finds, as when the server's
	// defaults change after the settings were saved.
	clash := From("acme/app", s.Base)
	clash.Label, clash.StrongLabel = s.Base.Tasks.StrongLabel, ""
	if err := clash.Validate(); err != nil {
		t.Fatalf("test settings should pass Validate: %v", err)
	}
	if err := clash.ValidateWith(s.Base); err == nil {
		t.Fatal("test settings should clash with the server's")
	}
	s.byRepo = map[string]Settings{key("acme/app"): clash}

	if _, _, err := s.Update("acme/app", func(st *Settings) { st.StartsPaused, st.MaxAgents = true, 3 }); err == nil {
		t.Fatal("a pause with another change wasn't checked")
	}
	_, after, err := s.Update("acme/app", func(st *Settings) { st.StartsPaused, st.UpdatedBy = true, "launchers" })
	if err != nil || !after.StartsPaused {
		t.Fatalf("pause refused: %v", err)
	}
	if got, _ := s.Get("acme/app"); !got.StartsPaused || got.Label != clash.Label {
		t.Fatalf("saved %+v", got)
	}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.StartsPaused = false }); err == nil {
		t.Fatal("a resume (looser) wasn't checked")
	}
	if got, _ := s.Get("acme/app"); !got.StartsPaused {
		t.Fatal("a refused resume was saved")
	}

	// After a restart the pause comes back.
	restarted := &Store{Base: s.Base}
	if n, _ := restarted.Restore(s.All()); n != 1 {
		t.Fatalf("restored %d rows, want 1", n)
	}
	if got, _ := restarted.Get("acme/app"); !got.StartsPaused {
		t.Fatal("the pause was lost on restart")
	}
}

// A pause is still checked on its own (Validate): a row Restore would drop
// is never saved, so a pause can't vanish silently on restart.
func TestUpdatePauseStillValidated(t *testing.T) {
	base := config.Default()
	base.Leases.TTLMinutes = MinClaimMinutes - 5 // the server allows it, a repository's settings don't
	s := &Store{Base: base}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.StartsPaused = true }); err == nil {
		t.Fatal("a pause that Restore would drop was saved")
	}
	if _, ok := s.Get("acme/app"); ok {
		t.Fatal("a refused pause was saved")
	}
}
