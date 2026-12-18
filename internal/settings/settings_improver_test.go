package settings

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

// improver and improver_daily put over the server's (#2407): empty and 0
// keep the server's, a saved value Mergepace can't read counts as off or as
// the default number (never higher) and its row is kept, and new values
// outside the choices are refused.
func TestImproverSettings(t *testing.T) {
	t.Parallel()
	base := config.Default()
	base.Improver, base.ImproverDaily = config.ImproverOnceADay, 10
	at := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	st := good("acme/app", at)
	if c := st.Apply(base); c.ImproverLevel() != config.ImproverOnceADay || c.ImproverDailyStarts() != 10 {
		t.Fatalf("unset: %q, %d, want the server's", c.ImproverLevel(), c.ImproverDailyStarts())
	}
	st.Improver, st.ImproverDaily = " EVERY_6H ", 3
	st = st.Clean()
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	if c := st.Apply(base); c.ImproverLevel() != config.ImproverEvery6Hours || c.ImproverDailyStarts() != 3 {
		t.Fatalf("saved: %q, %d", c.ImproverLevel(), c.ImproverDailyStarts())
	}
	// Saved values Mergepace can't read (an older or a damaged row).
	st.Improver, st.ImproverDaily = "hourly", 99
	if c := st.Apply(base); c.ImproverLevel() != config.ImproverOff || c.ImproverDailyStarts() != config.DefaultImproverDaily {
		t.Fatalf("unreadable: %q, %d, want off and the default", c.ImproverLevel(), c.ImproverDailyStarts())
	}
	for name, edit := range map[string]func(*Settings){
		"improver":   func(st *Settings) { st.Improver = "hourly" },
		"daily low":  func(st *Settings) { st.ImproverDaily = -1 },
		"daily high": func(st *Settings) { st.ImproverDaily = config.MaxImproverDaily + 1 },
	} {
		row := good("acme/app", at)
		row.Label = "own-label"
		edit(&row)
		if row.Validate() == nil {
			t.Errorf("%s: accepted as new input", name)
		}
		s := &Store{Base: base}
		if n, _ := s.Restore([]Settings{row}); n != 1 {
			t.Errorf("%s: the saved row was dropped", name)
			continue
		}
		c := s.Config("acme/app")
		if c.Tasks.Label != "own-label" {
			t.Errorf("%s: label %q, want the row's kept", name, c.Tasks.Label)
		}
		if name != "improver" && c.ImproverDailyStarts() != config.DefaultImproverDaily {
			t.Errorf("%s: %d starts, want the default", name, c.ImproverDailyStarts())
		}
		if name == "improver" && c.ImproverLevel() != config.ImproverOff {
			t.Errorf("%s: improver %q, want off", name, c.ImproverLevel())
		}
	}
	ok := good("acme/app", at)
	ok.Improver, ok.ImproverDaily = config.ImproverOff, config.MaxImproverDaily
	if err := ok.Validate(); err != nil {
		t.Errorf("off, %d: %v", config.MaxImproverDaily, err)
	}
}

// Turning the improver on is looser; changing how often, turning it off,
// and values Mergepace can't read never are.
func TestImproverLooser(t *testing.T) {
	t.Parallel()
	at := func(v string) config.Config {
		c := config.Default()
		c.Improver = v
		return c
	}
	on := []string{"Looser: An agent may open bug and idea issues about how the team works."}
	for _, tc := range []struct {
		was, now string
		want     []string
	}{
		{"off", "daily", on},
		{"off", "every_6h", on},
		{"nonsense", "daily", on},
		{"daily", "every_6h", nil},
		{"every_6h", "daily", nil},
		{"daily", "off", nil},
		{"daily", "nonsense", nil},
		{"off", "off", nil},
	} {
		if got := ImproverLooser(at(tc.was), at(tc.now)); !slices.Equal(got, tc.want) {
			t.Errorf("%s to %s: %q, want %q", tc.was, tc.now, got, tc.want)
		}
	}
}

// The ideas setting (#2648): unset follows the server's, a saved value is
// put over it, and a saved value Mergepace can't read counts as ask (the
// stricter), is refused as new input, and never drops the saved row.
func TestIdeasSettings(t *testing.T) {
	t.Parallel()
	base := config.Default()
	at := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	st := good("acme/app", at)
	if c := st.Apply(base); c.IdeasLevel() != config.IdeasAsk {
		t.Fatalf("default: %q, want ask", c.IdeasLevel())
	}
	base.Ideas = config.IdeasDecide
	if c := st.Apply(base); c.IdeasLevel() != config.IdeasDecide {
		t.Fatalf("unset: %q, want the server's", c.IdeasLevel())
	}
	st.Ideas = " ASK "
	st = st.Clean()
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	if c := st.Apply(base); st.Ideas != config.IdeasAsk || c.IdeasLevel() != config.IdeasAsk {
		t.Fatalf("saved: %q, %q", st.Ideas, c.IdeasLevel())
	}
	row := good("acme/app", at)
	row.Label = "own-label"
	row.Ideas = "always"
	if err := row.Validate(); err == nil || !strings.Contains(err.Error(), "ideas setting") {
		t.Errorf("unreadable: %v, want refused as new input", err)
	}
	s := &Store{Base: base}
	if n, _ := s.Restore([]Settings{row}); n != 1 {
		t.Fatal("the saved row was dropped")
	}
	if c := s.Config("acme/app"); c.Tasks.Label != "own-label" || c.IdeasLevel() != config.IdeasAsk {
		t.Errorf("unreadable saved: label %q, ideas %q; want the row's label and ask", c.Tasks.Label, c.IdeasLevel())
	}
}

// Turning ideas to decide is looser; back to ask, and values Mergepace
// can't read, never are.
func TestIdeasLooser(t *testing.T) {
	t.Parallel()
	at := func(v string) config.Config {
		c := config.Default()
		c.Ideas = v
		return c
	}
	decide := []string{"Looser: agents decide which improvements get built"}
	for _, tc := range []struct {
		was, now string
		want     []string
	}{
		{"ask", "decide", decide},
		{"nonsense", "decide", decide},
		{"", "decide", decide},
		{"decide", "ask", nil},
		{"decide", "nonsense", nil},
		{"decide", "decide", nil},
		{"ask", "ask", nil},
		{"ask", "nonsense", nil},
	} {
		if got := IdeasLooser(at(tc.was), at(tc.now)); !slices.Equal(got, tc.want) {
			t.Errorf("%s to %s: %q, want %q", tc.was, tc.now, got, tc.want)
		}
	}
}
