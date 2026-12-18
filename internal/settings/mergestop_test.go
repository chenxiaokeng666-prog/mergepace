package settings

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

func TestMergeStopOnAndClean(t *testing.T) {
	at := time.Date(2026, 11, 8, 14, 0, 0, 0, time.UTC)
	var none *MergeStop
	if none.On() || (&MergeStop{Since: at, Ended: at.Add(time.Minute)}).On() || !(&MergeStop{Since: at}).On() {
		t.Fatal("On")
	}
	// An end before the start counts as not ended (fail closed); text is
	// cut and cleaned.
	m := (&MergeStop{PR: 1, Since: at, Ended: at.Add(-time.Minute), EndedBy: "x", Commit: "abc\n" + strings.Repeat("a", 100)}).clean()
	if !m.On() || m.EndedBy != "" || len(m.Commit) != MaxStopCommit || strings.ContainsRune(m.Commit, '\n') {
		t.Fatalf("cleaned %+v", m)
	}
}

// A stop is kept through JSON and Restore; Set never changes it, and
// clearing settings keeps it (it never quietly resumes).
func TestMergeStopKept(t *testing.T) {
	base := config.Default()
	s := &Store{Base: base}
	at := time.Date(2026, 11, 8, 14, 0, 0, 0, time.UTC)
	stop := &MergeStop{PR: 12, Commit: "0123456789ab", Since: at}
	if _, after, err := s.Update("acme/app", func(st *Settings) { st.MergeStop = stop }); err != nil || !after.MergeStop.On() {
		t.Fatalf("keep: %v, %+v", err, after.MergeStop)
	}
	st := s.For("acme/app")
	st.MergeStop, st.MaxAgents = nil, 7
	if err := s.Set(st); err != nil {
		t.Fatal(err)
	}
	if got := s.For("acme/app"); !got.MergeStop.On() || got.MaxAgents != 7 {
		t.Fatalf("Set dropped the stop: %+v", got)
	}
	b, _ := json.Marshal(s.For("acme/app"))
	var back Settings
	if err := json.Unmarshal(b, &back); err != nil || back.MergeStop == nil || back.MergeStop.PR != 12 {
		t.Fatalf("read back %+v (%v) from %s", back.MergeStop, err, b)
	}
	restarted := &Store{Base: base}
	if n, _ := restarted.Restore([]Settings{back}); n != 1 || !restarted.For("acme/app").MergeStop.On() {
		t.Fatalf("restored %d, %+v", n, restarted.For("acme/app").MergeStop)
	}
	if err := s.Reset("acme/app", at); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.Get("acme/app"); !ok || !got.MergeStop.On() || got.MaxAgents != base.Pace.MaxAgents {
		t.Fatalf("after reset %+v (saved %v), want the defaults, still stopped", got, ok)
	}
}

// Keeping or ending a stop is Mergepace's record, not a rule: it isn't
// held up by a clash with the server's settings, but anything more is.
func TestMergeStopSkipsServerChecks(t *testing.T) {
	s := &Store{Base: config.Default()}
	clash := From("acme/app", s.Base)
	clash.Label, clash.StrongLabel = s.Base.Tasks.StrongLabel, ""
	s.byRepo = map[string]Settings{key("acme/app"): clash}
	at := time.Date(2026, 11, 8, 14, 0, 0, 0, time.UTC)
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.MergeStop, st.MaxAgents = &MergeStop{Since: at}, 3 }); err == nil {
		t.Fatal("a stop with another change wasn't checked")
	}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.MergeStop = &MergeStop{PR: 1, Since: at} }); err != nil {
		t.Fatalf("stop refused: %v", err)
	}
	if _, after, err := s.Update("acme/app", func(st *Settings) {
		st.MergeStop = &MergeStop{PR: 1, Since: at, Ended: at.Add(time.Hour), EndedBy: "octo"}
	}); err != nil || after.MergeStop.On() {
		t.Fatalf("end refused: %v", err)
	}
}

// A repository's own rules that don't set the brake inherit the server's
// (rules saved before the brake existed never undo a stricter server
// brake); a value the repository's rules set is kept.
func TestApplyInheritsTheBrake(t *testing.T) {
	base := config.Default()
	base.Merge.MaxPerHour, base.Merge.StopAfterBreak = 5, "until_person"
	own := base.Merge
	own.MaxPerHour, own.StopAfterBreak = 0, ""
	got := Settings{Repo: "acme/app", Merge: &own}.Apply(base).Merge
	if got.MaxPerHour != 5 || got.StopAfterBreak != "until_person" {
		t.Fatalf("unset: %d %q", got.MaxPerHour, got.StopAfterBreak)
	}
	own.MaxPerHour, own.StopAfterBreak = 2, "until_green"
	got = Settings{Repo: "acme/app", Merge: &own}.Apply(base).Merge
	if got.MaxPerHour != 2 || got.StopAfterBreak != "until_green" {
		t.Fatalf("set: %d %q", got.MaxPerHour, got.StopAfterBreak)
	}
}
