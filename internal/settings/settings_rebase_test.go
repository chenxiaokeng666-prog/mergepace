package settings

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// #919 review: a change refused because another server copy saved the row
// meanwhile is merged onto that row (Rebase), never dropped: a pause made
// on either copy stays, each setting changed on only one copy keeps that
// change, and where both changed a safety setting the stricter wins.
func TestRebaseKeepsBothChanges(t *testing.T) {
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	saved := good("acme/app", at)
	pause := &Pause{By: "octo", Since: at}
	stop := &MergeStop{PR: 4, Since: at}
	ended := &MergeStop{PR: 3, Since: at.Add(-time.Hour), Ended: at.Add(-time.Minute)}

	cases := []struct {
		name         string
		mine, theirs func(*Settings)
		want         func(*Settings)
	}{
		{
			name:   "pause here, edit there",
			mine:   func(s *Settings) { s.Paused = pause },
			theirs: func(s *Settings) { s.MaxAgents = 6 },
			want:   func(s *Settings) { s.Paused, s.MaxAgents = pause, 6 },
		},
		{
			name:   "edit here, pause there",
			mine:   func(s *Settings) { s.MaxAgents = 6 },
			theirs: func(s *Settings) { s.Paused = pause },
			want:   func(s *Settings) { s.Paused, s.MaxAgents = pause, 6 },
		},
		{
			name:   "same setting changed on both: theirs",
			mine:   func(s *Settings) { s.MaxAgents = 6 },
			theirs: func(s *Settings) { s.MaxAgents = 2 },
			want:   func(s *Settings) { s.MaxAgents = 2 },
		},
		{
			name:   "mode changed on both: the stricter",
			mine:   func(s *Settings) { s.Mode = ModeWatch },
			theirs: func(s *Settings) { s.Mode = ModeHandOut },
			want:   func(s *Settings) { s.Mode = ModeWatch },
		},
		{
			name:   "stop after a bad merge on both: the one that is on",
			mine:   func(s *Settings) { s.MergeStop = stop },
			theirs: func(s *Settings) { s.MergeStop = ended },
			want:   func(s *Settings) { s.MergeStop = stop },
		},
		{
			name:   "starts paused here, edit there",
			mine:   func(s *Settings) { s.StartsPaused = true },
			theirs: func(s *Settings) { s.ClaimMinutes = 50 },
			want:   func(s *Settings) { s.StartsPaused, s.ClaimMinutes = true, 50 },
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var s Store
			s.Restore([]Settings{saved})
			if _, _, err := s.Update("acme/app", func(st *Settings) { c.mine(st); st.UpdatedAt = at.Add(time.Second) }); err != nil {
				t.Fatal(err)
			}
			theirs := saved
			c.theirs(&theirs)
			theirs.UpdatedAt = at.Add(2 * time.Second)
			left, _ := s.Rebase("acme/app", theirs, true)
			if want := !strings.HasPrefix(c.name, "same setting"); left != want {
				t.Fatalf("left to write: %v, want %v", left, want)
			}
			got, _ := s.Get("acme/app")
			want := saved
			c.want(&want)
			got.UpdatedAt, want.UpdatedAt = time.Time{}, time.Time{}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("merged:\n got %+v\nwant %+v", got, want)
			}
			if u := s.Unwritten(); left && (len(u) != 1 || !reflect.DeepEqual(u[0].Settings, mustGet(&s))) {
				t.Fatalf("unwritten: %+v", u)
			}
		})
	}

	// Their pause wins over a resume made here on an older copy.
	var s Store
	paused := saved
	paused.Paused = pause
	s.Restore([]Settings{paused})
	s.Update("acme/app", func(st *Settings) { st.Paused = nil })
	other := saved
	other.Paused = &Pause{By: "octo/b", Since: at.Add(time.Second)}
	s.Rebase("acme/app", other, true)
	if got, _ := s.Get("acme/app"); got.Paused == nil || got.Paused.By != "octo/b" {
		t.Fatalf("their newer pause: %+v", got.Paused)
	}
}

// #919 review finding 2: a change made here while the refused one was being
// written is merged too, and memory is then based on the saved row, so
// the next write (on that row's version) never undoes the other copy's
// pause.
func TestRebaseWithLaterChange(t *testing.T) {
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	saved := good("acme/app", at)
	var s Store
	s.Restore([]Settings{saved})
	s.Update("acme/app", func(st *Settings) { st.ClaimMinutes = 50 })
	inFlight := s.Unwritten()
	s.Update("acme/app", func(st *Settings) { st.MaxAgents = 6 }) // made meanwhile
	theirs := saved
	theirs.Paused = &Pause{By: "octo", Since: at}
	_ = inFlight // refused by the database
	s.Rebase("acme/app", theirs, true)
	got, _ := s.Get("acme/app")
	if got.Paused == nil || got.ClaimMinutes != 50 || got.MaxAgents != 6 {
		t.Fatalf("merged: %+v", got)
	}

	// Written with a later change: the later change is based on what was
	// written, so a rebase keeps only what changed after it.
	var w Store
	w.Restore([]Settings{saved})
	w.Update("acme/app", func(st *Settings) { st.ClaimMinutes = 50 })
	c := w.Unwritten()[0]
	w.Update("acme/app", func(st *Settings) { st.MaxAgents = 6 })
	w.Written(c)
	theirs = c.Settings
	theirs.ClaimMinutes = 40 // another copy changed it after c was saved
	w.Rebase("acme/app", theirs, true)
	if got, _ := w.Get("acme/app"); got.ClaimMinutes != 40 || got.MaxAgents != 6 {
		t.Fatalf("after a written change: %+v", got)
	}

	// Nothing changed here beyond the saved row: nothing left to write.
	var n Store
	n.Restore([]Settings{saved})
	n.Update("acme/app", func(st *Settings) { st.MaxAgents = 6 })
	same := saved
	same.MaxAgents = 6
	n.Update("acme/app", func(st *Settings) { st.UpdatedAt = same.UpdatedAt })
	if left, _ := n.Rebase("acme/app", n.Unwritten()[0].Settings, true); left || len(n.Unwritten()) != 0 {
		t.Fatal("a row that already holds the change is written again")
	}

	// Cleared here while the other copy paused: the pause stays.
	var r Store
	r.Restore([]Settings{saved})
	if err := r.Reset("acme/app", at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	r.Rebase("acme/app", theirs2(saved, at), true)
	if got, ok := r.Get("acme/app"); !ok || got.Paused == nil {
		t.Fatalf("cleared here, paused there: %+v %v", got, ok)
	}
}

func theirs2(saved Settings, at time.Time) Settings {
	saved.Paused = &Pause{By: "octo", Since: at}
	return saved
}

func mustGet(s *Store) Settings {
	st, _ := s.Get("acme/app")
	return st
}

// #919 review finding 1: a merge that doesn't pass Validate (Fewest raised
// there, Most lowered here) starts from the saved row but keeps the pause
// made here, and names what it dropped.
func TestRebaseInvalidMergeKeepsPause(t *testing.T) {
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	saved := good("acme/app", at) // Fewest 1, Most 4
	var s Store
	s.Restore([]Settings{saved})
	if _, _, err := s.Update("acme/app", func(st *Settings) {
		st.MaxAgents = 2
		st.Paused = &Pause{By: "octo/b", Since: at}
		st.Mode = ModeWatch
		off := false
		st.MergepaceMerges = &off // doesn't conflict: must be kept
		st.ClaimMinutes = 45
		st.UpdatedAt = at.Add(time.Second)
	}); err != nil {
		t.Fatal(err)
	}
	theirs := saved
	theirs.MinAgents, theirs.UpdatedAt = 3, at.Add(2*time.Second)
	left, dropped := s.Rebase("acme/app", theirs, true)
	if !left {
		t.Fatal("nothing left to write: the pause would be lost")
	}
	got, _ := s.Get("acme/app")
	if got.Paused == nil || got.MinAgents != 3 || got.MaxAgents != 4 || CleanMode(got.Mode) != ModeWatch {
		t.Fatalf("merged: %+v", got)
	}
	if got.MergepaceMerges == nil || *got.MergepaceMerges || got.ClaimMinutes != 45 {
		t.Fatalf("a change made here that fits was dropped: %+v", got)
	}
	if !reflect.DeepEqual(dropped, []string{"max_agents"}) {
		t.Fatalf("dropped: %v", dropped)
	}
	if u := s.Unwritten(); len(u) != 1 || u[0].Settings.Paused == nil {
		t.Fatalf("unwritten: %+v", u)
	}

	// A resume made here isn't forced onto a row that doesn't fit: the
	// saved row's pause stays.
	var r Store
	paused := saved
	paused.Paused = &Pause{By: "octo", Since: at}
	r.Restore([]Settings{paused})
	r.Update("acme/app", func(st *Settings) { st.Paused, st.MaxAgents = nil, 2 })
	theirs = paused
	theirs.MinAgents = 3
	if left, _ := r.Rebase("acme/app", theirs, true); left {
		t.Fatal("left to write, but the saved row already holds the strictest")
	}
	if got, _ := r.Get("acme/app"); got.Paused == nil {
		t.Fatal("the saved row's pause was dropped")
	}
}

// #919 review (5104bfa) finding 1: a pause that has ended, or a shorter
// one, never wins over a pause made here (StricterPause), whether the
// merge passes Validate or not.
func TestRebaseKeepsStricterPause(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	at := now.Add(-time.Hour)
	saved := good("acme/app", at) // Fewest 1, Most 4

	// The saved row still holds a pause that ended (not cleared yet). B
	// pauses with no end and lowers Most; A raises Fewest and writes
	// first: the merge doesn't fit, and B's pause must be kept.
	ended := saved
	ended.Paused = &Pause{By: "octo/a", Since: now.Add(-4 * time.Hour), Until: now.Add(-3 * time.Hour)}
	var s Store
	s.Restore([]Settings{ended})
	if _, _, err := s.Update("acme/app", func(st *Settings) {
		st.MaxAgents = 2
		st.Paused = &Pause{By: "octo/b", Since: now}
		st.UpdatedAt = now
	}); err != nil {
		t.Fatal(err)
	}
	theirs := ended
	theirs.MinAgents, theirs.UpdatedAt = 3, now.Add(time.Second)
	left, dropped := s.Rebase("acme/app", theirs, true)
	got := mustGet(&s)
	if !left || got.Paused == nil || got.Paused.By != "octo/b" || !got.Paused.On(now) {
		t.Fatalf("left %v, paused %+v: the ended pause won", left, got.Paused)
	}
	if !reflect.DeepEqual(dropped, []string{"max_agents"}) {
		t.Fatalf("dropped: %v", dropped)
	}

	// Both pause: B with no end, A until +10 min, A writes first. B's
	// pause (no end) is stricter and is kept.
	for _, mineUntil := range []time.Duration{0, time.Hour} {
		var b Store
		b.Restore([]Settings{saved})
		mine := &Pause{By: "octo/b", Since: now}
		if mineUntil > 0 {
			mine.Until = now.Add(mineUntil)
		}
		b.Update("acme/app", func(st *Settings) { st.Paused, st.UpdatedAt = mine, now })
		theirs := saved
		theirs.Paused = &Pause{By: "octo/a", Since: now, Until: now.Add(10 * time.Minute)}
		theirs.UpdatedAt = now.Add(time.Second)
		left, _ := b.Rebase("acme/app", theirs, true)
		got := mustGet(&b)
		if !left || got.Paused == nil || got.Paused.By != "octo/b" || !got.Paused.Until.Equal(mine.Until) {
			t.Fatalf("mine until +%v: left %v, paused %+v; want mine", mineUntil, left, got.Paused)
		}
	}

	// The other way round: B pauses until +10 min, A with no end. A's
	// pause is stricter: nothing of B's is left to write.
	var c Store
	c.Restore([]Settings{saved})
	c.Update("acme/app", func(st *Settings) {
		st.Paused, st.UpdatedAt = &Pause{By: "octo/b", Since: now, Until: now.Add(10 * time.Minute)}, now
	})
	theirs = saved
	theirs.Paused, theirs.UpdatedAt = &Pause{By: "octo/a", Since: now}, now.Add(time.Second)
	if left, _ := c.Rebase("acme/app", theirs, true); left {
		t.Fatal("left to write, but the saved row already holds the stricter pause")
	}
	if got := mustGet(&c); got.Paused == nil || got.Paused.By != "octo/a" {
		t.Fatalf("paused %+v; want the saved row's", got.Paused)
	}
}

func TestStricterPause(t *testing.T) {
	now := time.Now()
	forever := &Pause{By: "a", Since: now}
	forever2 := &Pause{By: "e", Since: now}
	short := &Pause{By: "b", Since: now, Until: now.Add(time.Minute)}
	long := &Pause{By: "c", Since: now, Until: now.Add(time.Hour)}
	ended := &Pause{By: "d", Since: now.Add(-time.Hour), Until: now.Add(-time.Minute)}
	for _, c := range []struct{ a, b, want *Pause }{
		{nil, nil, nil},
		{forever, nil, forever},
		{nil, forever, forever},
		{ended, nil, nil},
		{forever, ended, forever},
		{ended, short, short},
		{short, forever, forever},
		{forever, short, forever},
		{short, long, long},
		{long, short, long},
		{forever, forever2, forever2}, // a tie: b
	} {
		if got := StricterPause(c.a, c.b, now); got != c.want {
			t.Errorf("StricterPause(%+v, %+v) = %+v; want %+v", c.a, c.b, got, c.want)
		}
	}
}
