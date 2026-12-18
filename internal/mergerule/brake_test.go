package mergerule

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBrakeDefaults(t *testing.T) {
	p := Default()
	if p.MergesPerHour() != DefaultMaxPerHour || p.StopAfter() != StopUntilGreen {
		t.Fatalf("defaults: %d, %q", p.MergesPerHour(), p.StopAfter())
	}
	// Values Mergepace can't read count as the strictest (fail closed).
	p.MaxPerHour, p.StopAfterBreak = 5000, "sometimes"
	if p.MergesPerHour() != 1 || p.StopAfter() != StopUntilPerson {
		t.Fatalf("unknown values: %d, %q, want 1 and until_person", p.MergesPerHour(), p.StopAfter())
	}
	p.MaxPerHour, p.StopAfterBreak = 12, StopOff
	if p.MergesPerHour() != 12 || p.StopAfter() != StopOff {
		t.Fatalf("set: %d, %q", p.MergesPerHour(), p.StopAfter())
	}
}

func TestBrakeValidate(t *testing.T) {
	for _, tc := range []struct {
		n    int
		stop string
		ok   bool
	}{
		{0, "", true}, {1, StopUntilPerson, true}, {MaxMaxPerHour, StopOff, true}, {30, StopUntilGreen, true},
		{-1, "", false}, {MaxMaxPerHour + 1, "", false}, {30, "never", false}, {30, "Until_Green", false},
	} {
		p := Default()
		p.MaxPerHour, p.StopAfterBreak = tc.n, tc.stop
		if err := p.Validate(); (err == nil) != tc.ok {
			t.Errorf("max_per_hour %d, stop_after_break %q: err %v, want ok %v", tc.n, tc.stop, err, tc.ok)
		}
	}
}

// The brake isn't part of a preset: setting it keeps the preset's name.
func TestBrakeKeepsThePreset(t *testing.T) {
	p := Default()
	p.MaxPerHour, p.StopAfterBreak = 10, StopUntilPerson
	// The default is the only_docs set since #137 (it was low_risk).
	if got := p.Normalize(); got.Preset != "only_docs" || got.MaxPerHour != 10 || got.StopAfterBreak != StopUntilPerson {
		t.Fatalf("normalized: %+v", got)
	}
}

func TestBrakeChanges(t *testing.T) {
	saved := Default()
	if c := BrakeChanges(saved, saved); c != nil {
		t.Fatalf("no change: %+v", c)
	}
	// Writing the default out changes nothing.
	now := saved
	now.MaxPerHour, now.StopAfterBreak = DefaultMaxPerHour, StopUntilGreen
	if c := BrakeChanges(saved, now); c != nil {
		t.Fatalf("defaults written out: %+v", c)
	}
	now.MaxPerHour, now.StopAfterBreak = 100, StopOff
	c := BrakeChanges(saved, now)
	if len(c) != 2 || c[0].Kind != ChangeLooser || c[1].Kind != ChangeLooser ||
		!strings.HasPrefix(c[0].Text, "Looser: Mergepace merges at most 100 pull requests an hour (was 30).") ||
		c[1].Text != "Looser: after a merge breaks main: don't stop (was: stop until a person resumes it or main is green for 30 minutes)." {
		t.Fatalf("looser: %+v", c)
	}
	c = BrakeChanges(now, saved)
	if len(c) != 2 || c[0].Kind != ChangeStricter || c[1].Kind != ChangeStricter {
		t.Fatalf("stricter: %+v", c)
	}
	strict := saved
	strict.StopAfterBreak = StopUntilPerson
	if c := BrakeChanges(strict, saved); len(c) != 1 || c[0].Kind != ChangeLooser {
		t.Fatalf("until_person to until_green: %+v, want looser", c)
	}
}

// merge.fresh_base (#3764): unset is on; only an explicit off turns it
// off, and turning it off is looser.
func TestFreshBase(t *testing.T) {
	t.Parallel()
	p := Default()
	if !p.FreshBaseOn() {
		t.Fatal("unset: off, want on")
	}
	on := true
	p.FreshBase = &on
	if !p.FreshBaseOn() {
		t.Fatal("true: off, want on")
	}
	off := Default()
	off.FreshBase = FreshBaseOff()
	if off.FreshBaseOn() {
		t.Fatal("false: on, want off")
	}
	// Not part of a preset.
	if got := off.Normalize(); got.Preset != "only_docs" || got.FreshBaseOn() {
		t.Fatalf("normalized: %+v", got)
	}
	if err := off.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	// Writing the default out changes nothing.
	if c := BrakeChanges(Default(), p); c != nil {
		t.Fatalf("on written out: %+v", c)
	}
	c := BrakeChanges(Default(), off)
	if len(c) != 1 || c[0].Kind != ChangeLooser || !strings.HasPrefix(c[0].Text, "Looser: Mergepace no longer waits for a fresh base") {
		t.Fatalf("turned off: %+v", c)
	}
	c = BrakeChanges(off, Default())
	if len(c) != 1 || c[0].Kind != ChangeStricter || !strings.HasPrefix(c[0].Text, "Stricter: Mergepace waits for a fresh base") {
		t.Fatalf("turned on: %+v", c)
	}
}

// merge.fresh_base reads from JSON (YAML: internal/config); unset is left
// out.
func TestFreshBaseDecodes(t *testing.T) {
	t.Parallel()
	var p Policy
	if err := json.Unmarshal([]byte(`{"default":{"merge":"agent"},"fresh_base":false}`), &p); err != nil || p.FreshBaseOn() {
		t.Fatalf("json false: %v, on %v", err, p.FreshBaseOn())
	}
	b, _ := json.Marshal(Default())
	if strings.Contains(string(b), "fresh_base") {
		t.Fatalf("unset written out: %s", b)
	}
}

// WithBrake takes the whole brake as saved (unset with nothing saved);
// KeepBrakeInForce puts back the saved value of each choice left as the one
// in force, so an inherited value stays unset.
func TestWithBrake(t *testing.T) {
	t.Parallel()
	saved := Default()
	saved.MaxPerHour, saved.StopAfterBreak, saved.FreshBase = 5, StopUntilPerson, FreshBaseOff()
	p := Default()
	p.MaxPerHour, p.StopAfterBreak = 60, StopOff
	if got := p.WithBrake(&saved); got.MaxPerHour != 5 || got.StopAfterBreak != StopUntilPerson || got.FreshBaseOn() {
		t.Fatalf("as saved: %+v", got)
	}
	if got := p.WithBrake(nil); got.MaxPerHour != 0 || got.StopAfterBreak != "" || got.FreshBase != nil {
		t.Fatalf("nothing saved: %+v", got)
	}
	// Picked as shown (the defaults in force), nothing saved: all unset.
	on := true
	shown := Default()
	shown.MaxPerHour, shown.StopAfterBreak, shown.FreshBase = DefaultMaxPerHour, StopUntilGreen, &on
	if got := shown.KeepBrakeInForce(nil, Default()); got.MaxPerHour != 0 || got.StopAfterBreak != "" || got.FreshBase != nil {
		t.Fatalf("kept as in force: %+v", got)
	}
	// A changed pick stays as picked.
	shown.FreshBase = FreshBaseOff()
	if got := shown.KeepBrakeInForce(nil, Default()); got.FreshBaseOn() || got.MaxPerHour != 0 {
		t.Fatalf("turned off: %+v", got)
	}
}
