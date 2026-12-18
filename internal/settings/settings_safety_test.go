package settings

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

// #919 review finding 2: a saved row this copy can't read is never taken
// as "no settings": a pause held here stays (fail closed).
func TestUnreadableRowKeepsMemory(t *testing.T) {
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	paused := good("acme/app", at)
	paused.Paused = &Pause{By: "octo", Since: at}
	bad := paused
	bad.Paused, bad.MaxAgents = nil, MaxAgents+50 // fails Validate here

	// Sync: named unreadable by the database read, or in rows but invalid.
	for name, sync := range map[string]func(*Store){
		"named":   func(s *Store) { s.Sync(map[string]Settings{}, []string{"Acme/App"}) },
		"invalid": func(s *Store) { s.Sync(map[string]Settings{"acme/app": bad}, nil) },
	} {
		var s Store
		s.Restore([]Settings{paused})
		sync(&s)
		if got, ok := s.Get("acme/app"); !ok || got.Paused == nil {
			t.Fatalf("Sync (%s): %+v %v; want the pause kept", name, got, ok)
		}
	}

	// Adopt: not used.
	var a Store
	a.Restore([]Settings{paused})
	if a.Adopt("acme/app", bad, true) {
		t.Fatal("Adopt used a row that doesn't pass Validate")
	}
	if got, _ := a.Get("acme/app"); got.Paused == nil {
		t.Fatal("Adopt dropped the pause")
	}

	// Rebase: memory and what is left to write stay.
	var r Store
	r.Restore([]Settings{paused})
	r.Update("acme/app", func(st *Settings) { st.ClaimMinutes = 50 })
	if left, _ := r.Rebase("acme/app", bad, true); left {
		t.Fatal("Rebase onto an unreadable row")
	}
	if got, _ := r.Get("acme/app"); got.Paused == nil || got.ClaimMinutes != 50 || len(r.Unwritten()) != 1 {
		t.Fatalf("Rebase changed memory: %+v, unwritten %d", got, len(r.Unwritten()))
	}
}

// #919 review (5423e44) finding 2: Patch only ever puts the safety
// settings onto a row the stricter way, and keeps every other key.
func TestSafetyPatch(t *testing.T) {
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	sf := Safety{Paused: &Pause{By: "octo/b", Since: at}, MergeStop: &MergeStop{PR: 7, Since: at}, Mode: ModeHandOut, StartsPaused: true}
	out, changed, err := sf.Patch([]byte(`{"repo":"acme/app","max_agents":150,"future":{"x":1},"mode":"full"}`), time.Now())
	if err != nil || !changed {
		t.Fatalf("changed %v, err %v", changed, err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got["max_agents"] != float64(150) || got["future"] == nil || got["mode"] != ModeHandOut || got["starts_paused"] != true ||
		got["paused"] == nil || got["merge_stop"] == nil {
		t.Fatalf("patched: %s", out)
	}
	if _, again, _ := sf.Patch(out, time.Now()); again {
		t.Fatal("patching twice changed the row again")
	}

	// Stricter or unreadable values already there are kept.
	row := `{"repo":"acme/app","paused":{"by":"octo/a"},"mode":"watch_only","merge_stop":"??","starts_paused":"??"}`
	if out, changed, err := sf.Patch([]byte(row), time.Now()); err != nil || changed || string(out) != row {
		t.Fatalf("changed %v, err %v: %s", changed, err, out)
	}
	// A pause on the row that has ended, or ends sooner, is replaced by
	// the pause made here; one with no end is kept.
	now := time.Now().UTC()
	mine := Safety{Paused: &Pause{By: "octo/b", Since: now, Until: now.Add(time.Hour)}}
	for row, want := range map[string]bool{
		`{"repo":"acme/app","paused":{"by":"octo/a","since":"2026-01-01T00:00:00Z","until":"2026-01-02T00:00:00Z"}}`:                                          true,
		`{"repo":"acme/app","paused":{"by":"octo/a","since":"` + now.Format(time.RFC3339) + `","until":"` + now.Add(time.Minute).Format(time.RFC3339) + `"}}`: true,
		`{"repo":"acme/app","paused":{"by":"octo/a","since":"` + now.Format(time.RFC3339) + `"}}`:                                                             false,
		`{"repo":"acme/app","paused":"??"}`: false,
	} {
		out, changed, err := mine.Patch([]byte(row), now)
		if err != nil || changed != want {
			t.Fatalf("%s: changed %v, err %v; want changed %v", row, changed, err, want)
		}
		var p struct{ Paused *Pause }
		if want && (json.Unmarshal(out, &p) != nil || p.Paused == nil || p.Paused.By != "octo/b") {
			t.Fatalf("%s: patched %s", row, out)
		}
	}
	// A pause made here that has ended adds nothing.
	if _, changed, _ := (Safety{Paused: &Pause{By: "b", Since: now.Add(-time.Hour), Until: now.Add(-time.Minute)}}).Patch([]byte(`{"repo":"acme/app"}`), now); changed {
		t.Fatal("an ended pause was put onto the row")
	}
	if _, _, err := sf.Patch([]byte(`[1]`), time.Now()); err == nil {
		t.Fatal("a row that isn't an object was patched")
	}
	if !(Safety{}).Empty() || sf.Empty() {
		t.Fatal("Empty")
	}
}

// PendingSafety names only the safety settings changed here the stricter
// way.
func TestPendingSafety(t *testing.T) {
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	paused := good("acme/app", at)
	paused.Paused = &Pause{By: "octo", Since: at}
	var s Store
	s.Restore([]Settings{paused, good("acme/web", at)})
	if !s.PendingSafety("acme/app").Empty() {
		t.Fatal("nothing changed, yet safety pending")
	}
	s.Update("acme/app", func(st *Settings) { st.Paused, st.Mode = nil, ModeFull })
	if sf := s.PendingSafety("acme/app"); !sf.Empty() {
		t.Fatalf("a resume is pending as safety: %+v", sf)
	}
	s.Update("acme/web", func(st *Settings) { st.Paused, st.Mode = &Pause{By: "octo", Since: at}, ModeWatch })
	if sf := s.PendingSafety("acme/web"); sf.Paused == nil || sf.Mode != ModeWatch {
		t.Fatalf("pending: %+v", sf)
	}
}

// #1287: Sync names the repositories whose settings it changed (taken,
// changed or cleared), not those left as they were, changed here and not
// written yet, or unreadable.
func TestSyncNamesChanged(t *testing.T) {
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	var s Store
	s.Restore([]Settings{good("acme/same", at), good("Acme/Changed", at), good("acme/cleared", at), good("acme/unreadable", at)})
	mine := good("acme/mine", at)
	if err := s.Set(mine); err != nil {
		t.Fatal(err)
	}
	changed := good("Acme/Changed", at)
	changed.MaxAgents = 2
	theirs := good("acme/mine", at)
	theirs.MaxAgents = 3
	rows := map[string]Settings{
		"acme/same":    good("acme/same", at),
		"acme/changed": changed,
		"acme/new":     good("acme/new", at),
		"acme/mine":    theirs,
	}
	got, kept := s.Sync(rows, []string{"acme/unreadable"})
	if want := []string{"acme/changed", "acme/cleared", "acme/new"}; !slices.Equal(got, want) {
		t.Fatalf("changed: %v, want %v", got, want)
	}
	if !slices.Equal(kept, []string{"acme/mine"}) {
		t.Fatalf("kept: %v", kept)
	}
	if got, _ := s.Sync(rows, []string{"acme/unreadable"}); len(got) != 0 {
		t.Fatalf("changed again with nothing new: %v", got)
	}
}

// #1287: changes made on a hold (a pause by HeldUnreadable, standing in
// for a row this copy couldn't read) are merged onto the saved row once it
// reads: the saved value is kept where it differs from the hold, and the
// change made here it drops is named.
func TestRebaseOnHoldNamesDropped(t *testing.T) {
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	s := Store{Base: config.Default()}
	hold := From("acme/app", s.Base)
	hold.Paused = &Pause{By: HeldUnreadable, Since: at}
	if !s.Adopt("acme/app", hold, true) {
		t.Fatal("hold not adopted")
	}
	if s.ChangedOnHold("acme/app") {
		t.Fatal("nothing changed yet")
	}
	saved := good("acme/app", at)
	saved.ClaimMinutes = hold.ClaimMinutes + 5
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.ClaimMinutes = hold.ClaimMinutes + 10 }); err != nil {
		t.Fatal(err)
	}
	if !s.ChangedOnHold("acme/app") {
		t.Fatal("the change isn't known as made on the hold")
	}
	_, dropped := s.Rebase("acme/app", saved, true)
	got, _ := s.Get("acme/app")
	if got.ClaimMinutes != saved.ClaimMinutes || got.Paused != nil {
		t.Fatalf("rebased: %+v; want the saved row's claim minutes, the hold gone", got)
	}
	if !slices.Equal(dropped, []string{"claim_minutes"}) {
		t.Fatalf("dropped %v, want [claim_minutes]", dropped)
	}
}

// #1292: a stop that holds merges where none was is stricter (saved even
// while the repository's ID can't be read); a record that holds nothing,
// a red checked as not a bad merge, isn't.
func TestOnlyStricterMergeStop(t *testing.T) {
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	before := From("acme/app", config.Default())
	on, checked := before, before
	on.MergeStop = &MergeStop{PR: 4, Since: at}
	checked.MergeStop = &MergeStop{Ended: at, Checked: at, CheckedPR: 4}
	if !onlyStricter(before, on) {
		t.Error("a stop that holds: want stricter")
	}
	if onlyStricter(before, checked) {
		t.Error("a checked red that holds nothing: want not stricter")
	}
	if checked.MergeStop.On() || !checked.MergeStop.CheckedNotBad(at, 4) || checked.MergeStop.CheckedNotBad(at, 5) || checked.MergeStop.CheckedNotBad(at.Add(time.Second), 4) {
		t.Errorf("checked record: %+v", checked.MergeStop)
	}
	var none *MergeStop
	if none.CheckedNotBad(at, 4) || (&MergeStop{Checked: at}).CheckedNotBad(at, 0) {
		t.Error("nothing checked: want false")
	}
}

// #1295: UpdateSaved changes only a repository with saved settings: with
// none it writes no row, so the repository keeps following the server's
// settings.
func TestUpdateSavedNeedsARow(t *testing.T) {
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	s := Store{Base: config.Default()}
	check := func(st *Settings) { st.MergeStop = &MergeStop{Ended: at, Checked: at, CheckedPR: 4} }
	if _, _, saved, err := s.UpdateSaved("acme/app", check); err != nil || saved {
		t.Fatalf("no row: saved %v, err %v; want nothing saved", saved, err)
	}
	if st, ok := s.Get("acme/app"); ok {
		t.Fatalf("no row: wrote %+v", st)
	}
	s.Restore([]Settings{good("acme/app", at)})
	_, after, saved, err := s.UpdateSaved("acme/app", check)
	if err != nil || !saved || !after.MergeStop.CheckedNotBad(at, 4) {
		t.Fatalf("a row: saved %v, err %v, %+v", saved, err, after.MergeStop)
	}
	if st, _ := s.Get("acme/app"); !st.MergeStop.CheckedNotBad(at, 4) {
		t.Fatalf("a row: kept %+v", st.MergeStop)
	}
}

// #1292: outside a hold, when both copies changed the same setting, the
// saved row's value wins and this copy's edit is named in dropped, for
// the caller to log; a different setting changed on each side is kept,
// and a safety setting both changed merges the stricter way, unnamed.
func TestRebaseNamesTheSameSettingChangedOnBoth(t *testing.T) {
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	saved := good("acme/app", at)
	cases := []struct {
		name         string
		mine, theirs func(*Settings)
		want         []string
	}{
		{"same setting", func(s *Settings) { s.ClaimMinutes = saved.ClaimMinutes + 10 }, func(s *Settings) { s.ClaimMinutes = saved.ClaimMinutes + 5 }, []string{"claim_minutes"}},
		{"same value", func(s *Settings) { s.ClaimMinutes = saved.ClaimMinutes + 5 }, func(s *Settings) { s.ClaimMinutes = saved.ClaimMinutes + 5 }, nil},
		{"different settings", func(s *Settings) { s.ClaimMinutes = saved.ClaimMinutes + 10 }, func(s *Settings) { s.MaxAgents = 6 }, nil},
		{"both paused", func(s *Settings) { s.Paused = &Pause{By: "octo", Since: at} }, func(s *Settings) { s.Paused = &Pause{By: "octo/b", Since: at.Add(time.Second)} }, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var s Store
			s.Restore([]Settings{saved})
			if _, _, err := s.Update("acme/app", c.mine); err != nil {
				t.Fatal(err)
			}
			theirs := saved
			c.theirs(&theirs)
			_, dropped := s.Rebase("acme/app", theirs, true)
			if !slices.Equal(dropped, c.want) {
				t.Fatalf("dropped %v, want %v", dropped, c.want)
			}
		})
	}
}

// Reset drops a row whose only kept field is a "not bad" record (an ended
// MergeStop with Checked and no Since): it holds nothing, so the
// repository follows the server's settings again. A real stop, even
// ended, still keeps the row.
func TestResetDropsANotBadRecord(t *testing.T) {
	base := config.Default()
	s := &Store{Base: base}
	at := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	if err := s.Set(From("acme/app", base)); err != nil {
		t.Fatal(err)
	}
	if _, _, saved, err := s.UpdateSaved("acme/app", func(st *Settings) {
		st.MergeStop = &MergeStop{Ended: at, Checked: at, CheckedPR: 41}
	}); err != nil || !saved {
		t.Fatalf("UpdateSaved: saved %v, %v", saved, err)
	}
	if err := s.Reset("acme/app", at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.Get("acme/app"); ok {
		t.Fatalf("after reset %+v, want no saved settings", got)
	}

	ended := &MergeStop{PR: 7, Since: at.Add(-time.Hour), Ended: at, EndedBy: "octo", Checked: at, CheckedPR: 41}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.MaxAgents, st.MergeStop = 7, ended }); err != nil {
		t.Fatal(err)
	}
	if err := s.Reset("acme/app", at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Get("acme/app")
	if !ok || got.MergeStop == nil || got.MergeStop.PR != 7 || got.MaxAgents != base.Pace.MaxAgents {
		t.Fatalf("after reset %+v (saved %v), want the defaults with the ended stop kept", got, ok)
	}
}

// #157: "Only known agents" is off by default and kept the stricter way: a
// save of the other settings (Set) or a reset keeps it on, only Update
// turns it off, a copy's pending change carries it, and Patch writes it
// onto a row this copy can't read.
func TestOnlyKnownAgentsKeptStricter(t *testing.T) {
	base := config.Default()
	at := time.Date(2026, 11, 10, 19, 0, 0, 0, time.UTC)
	if From("acme/app", base).OnlyKnownAgents {
		t.Fatal("on by default")
	}
	s := &Store{Base: base}
	s.Restore([]Settings{good("acme/app", at)})
	if _, after, err := s.Update("acme/app", func(st *Settings) { st.OnlyKnownAgents = true }); err != nil || !after.OnlyKnownAgents {
		t.Fatalf("turn on: %v %+v", err, after)
	}
	if sf := s.PendingSafety("acme/app"); !sf.OnlyKnownAgents || sf.Empty() {
		t.Fatalf("pending: %+v", sf)
	}
	st := s.For("acme/app")
	st.OnlyKnownAgents, st.MaxAgents = false, 3
	if err := s.Set(st); err != nil {
		t.Fatal(err)
	}
	if got := s.For("acme/app"); !got.OnlyKnownAgents || got.MaxAgents != 3 {
		t.Fatalf("a save of other settings turned it off: %+v", got)
	}
	if err := s.ResetKeeping("acme/app", at, func(Settings) (Settings, bool) { return Settings{}, false }); err != nil {
		t.Fatal(err)
	}
	if got := s.For("acme/app"); !got.OnlyKnownAgents {
		t.Fatal("a reset turned it off")
	}
	if _, after, err := s.Update("acme/app", func(st *Settings) { st.OnlyKnownAgents = false }); err != nil || after.OnlyKnownAgents {
		t.Fatalf("turn off: %v %+v", err, after)
	}

	out, changed, err := Safety{OnlyKnownAgents: true}.Patch([]byte(`{"repo":"acme/app","only_known_agents":false}`), at)
	if err != nil || !changed || !strings.Contains(string(out), `"only_known_agents":true`) {
		t.Fatalf("patch: %s %v %v", out, changed, err)
	}
	if _, changed, _ := (Safety{OnlyKnownAgents: true}).Patch([]byte(`{"only_known_agents":true}`), at); changed {
		t.Fatal("patched a row already on")
	}
}

// #1399: two copies saving at once never lose "Only known agents" turned
// on: merge3 keeps it beside the other copy's change, and keepSafety (a
// save that doesn't merge cleanly) keeps it on whatever the other copy
// saved; turning it off here doesn't undo the other copy's "on".
func TestOnlyKnownAgentsMergeKeepsOn(t *testing.T) {
	at := time.Date(2026, 11, 10, 19, 0, 0, 0, time.UTC)
	s := &Store{Base: config.Default()}
	base := good("acme/app", at)
	on, other := base, base
	on.OnlyKnownAgents = true
	other.MaxAgents = 5
	row := func(st Settings) savedRow { return savedRow{st, true} }

	if got := s.merge3(row(base), row(on), row(other), at).st; !got.OnlyKnownAgents || got.MaxAgents != 5 {
		t.Fatalf("merge3, on here, other change there: %+v", got)
	}
	if got := s.merge3(row(base), row(other), row(on), at).st; !got.OnlyKnownAgents || got.MaxAgents != 5 {
		t.Fatalf("merge3, other change here, on there: %+v", got)
	}
	if got := s.merge3(row(base), row(on), row(on), at).st; !got.OnlyKnownAgents {
		t.Fatalf("merge3, on in both: %+v", got)
	}

	if got := s.keepSafety(row(base), on, other, at); !got.OnlyKnownAgents || got.MaxAgents != 5 {
		t.Fatalf("keepSafety, on here: %+v", got)
	}
	off := on
	off.OnlyKnownAgents = false
	if got := s.keepSafety(row(on), off, on, at); !got.OnlyKnownAgents {
		t.Fatalf("keepSafety turned it off: %+v", got)
	}
	if got := s.keepSafety(savedRow{}, on, other, at); !got.OnlyKnownAgents {
		t.Fatalf("keepSafety without a base: %+v", got)
	}
}

// #5884: a repository's trusted CI statuses (ci.trusted_statuses) are its
// own list over the server's, under the server's lock; a saved list
// Mergepace can't read trusts none. Each pair loosens a rule, so only
// Update (a person's save) adds one: Set, a reset and two copies saving at
// once keep only pairs already in force.
func TestTrustedStatusesNeverLoosenOnTheirOwn(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
	ci := config.TrustedStatus{Name: "ci", By: "octo-owner"}
	lint := config.TrustedStatus{Name: "lint", By: "octo-owner"}
	list := func(l ...config.TrustedStatus) *[]config.TrustedStatus {
		if l == nil {
			l = []config.TrustedStatus{}
		}
		return &l
	}
	base := config.Default()
	base.CI.TrustedStatuses = []config.TrustedStatus{ci}

	// Apply: nil is the server's, a list (even empty) the repository's,
	// one it can't read none, and the server's lock narrows it.
	st := good("acme/app", at)
	if got := st.Apply(base).CI.TrustedStatuses; !slices.Equal(got, []config.TrustedStatus{ci}) {
		t.Fatalf("not set: %+v", got)
	}
	st.TrustedStatuses = list()
	if got := st.Apply(base).CI.TrustedStatuses; len(got) != 0 {
		t.Fatalf("own empty list: %+v", got)
	}
	st.TrustedStatuses = list(lint)
	if got := st.Apply(base).CI.TrustedStatuses; !slices.Equal(got, []config.TrustedStatus{lint}) {
		t.Fatalf("own list: %+v", got)
	}
	st.TrustedStatuses = list(ci, config.TrustedStatus{Name: "ci", By: "bad account"})
	if got := st.Apply(base).CI.TrustedStatuses; len(got) != 0 {
		t.Fatalf("own list it can't read: %+v", got)
	}
	if err := st.Validate(); err == nil {
		t.Fatal("a save of a list it can't read passed")
	}
	if err := st.validSaved(); err != nil {
		t.Fatalf("a saved row with a list it can't read is dropped (it would trust the server's): %v", err)
	}
	locked := base
	locked.Lock.Modes = map[string]string{"ci.trusted_statuses": config.LockStricter}
	st.TrustedStatuses = list(ci, lint)
	if got := st.Apply(locked).CI.TrustedStatuses; !slices.Equal(got, []config.TrustedStatus{ci}) {
		t.Fatalf("stricter lock: %+v", got)
	}
	locked.Lock.Modes["ci.trusted_statuses"] = config.LockLocked
	st.TrustedStatuses = list(lint)
	if got := st.Apply(locked).CI.TrustedStatuses; !slices.Equal(got, []config.TrustedStatus{ci}) {
		t.Fatalf("locked: %+v", got)
	}

	// Set never adds a pair, with or without a saved row; it may remove.
	s := &Store{Base: base}
	first := good("acme/app", at)
	first.TrustedStatuses = list(ci, lint)
	if err := s.Set(first); err != nil {
		t.Fatal(err)
	}
	if got := s.For("acme/app").TrustedStatuses; got == nil || !slices.Equal(*got, []config.TrustedStatus{ci}) {
		t.Fatalf("a first Set added a pair: %+v", got)
	}
	if _, after, err := s.Update("acme/app", func(st *Settings) { st.TrustedStatuses = list(ci, lint) }); err != nil || !slices.Equal(*after.TrustedStatuses, []config.TrustedStatus{ci, lint}) {
		t.Fatalf("Update: %v %+v", err, after.TrustedStatuses)
	}
	other := s.For("acme/app")
	other.TrustedStatuses, other.MaxAgents = list(ci, lint, config.TrustedStatus{Name: "e2e", By: "octo-owner"}), 3
	if err := s.Set(other); err != nil {
		t.Fatal(err)
	}
	if got := s.For("acme/app"); !slices.Equal(*got.TrustedStatuses, []config.TrustedStatus{ci, lint}) || got.MaxAgents != 3 {
		t.Fatalf("Set added a pair: %+v", got.TrustedStatuses)
	}
	other = s.For("acme/app")
	other.TrustedStatuses = nil // the server's, which trusts ci only
	if err := s.Set(other); err != nil {
		t.Fatal(err)
	}
	if got := s.For("acme/app").TrustedStatuses; got == nil || !slices.Equal(*got, []config.TrustedStatus{ci}) {
		t.Fatalf("Set back to the server's: %+v", got)
	}
	unread := s.For("acme/app")
	unread.TrustedStatuses = list(config.TrustedStatus{Name: "ci", By: "two words"})
	if err := s.Set(unread); err != nil {
		t.Fatalf("Set of a list it can't read: %v", err)
	}
	if got := s.For("acme/app").TrustedStatuses; got == nil || len(*got) != 0 {
		t.Fatalf("Set of a list it can't read: %+v", got)
	}

	// A reset keeps the repository's own list, never the server's wider one.
	if err := s.ResetKeeping("acme/app", at, func(Settings) (Settings, bool) { return Settings{}, false }); err != nil {
		t.Fatal(err)
	}
	if got := s.For("acme/app").TrustedStatuses; got == nil || len(*got) != 0 {
		t.Fatalf("a reset trusts the server's: %+v", got)
	}

	// Two copies at once: both changed it, the pairs both keep; a
	// clash kept here never adds one.
	row := func(st Settings) savedRow { return savedRow{st, true} }
	b := good("acme/app", at)
	b.TrustedStatuses = list(ci)
	mine, theirs := b, b
	mine.TrustedStatuses = list(ci, lint)
	theirs.TrustedStatuses = list()
	if got := s.merge3(row(b), row(mine), row(theirs), at).st.TrustedStatuses; got == nil || len(*got) != 0 {
		t.Fatalf("merge3, both changed: %+v", got)
	}
	theirs.TrustedStatuses = b.TrustedStatuses
	if got := s.keepSafety(row(b), mine, theirs, at).TrustedStatuses; !slices.Equal(*got, []config.TrustedStatus{ci}) {
		t.Fatalf("keepSafety added a pair: %+v", got)
	}
	mine.TrustedStatuses = list()
	if got := s.keepSafety(row(b), mine, theirs, at).TrustedStatuses; got == nil || len(*got) != 0 {
		t.Fatalf("keepSafety lost a removal: %+v", got)
	}
}
