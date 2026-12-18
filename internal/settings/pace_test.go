package settings

import (
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
)

func TestPaceLooser(t *testing.T) {
	base := config.Default()
	with := func(edit func(*config.Config)) config.Config {
		c := base
		edit(&c)
		return c
	}
	for _, c := range []struct {
		name string
		now  config.Config
		want []string
	}{
		{"same", base, nil},
		{"fewer starts", with(func(c *config.Config) { c.Pace.DailyStarts = base.Pace.DailyStarts - 1 }), nil},
		{"fewer agents", with(func(c *config.Config) { c.Pace.MaxAgents = base.Pace.MaxAgents - 1 }), nil},
		{"merging off", with(func(c *config.Config) { c.Merging.Enabled = false }), nil},
		{"more starts", with(func(c *config.Config) { c.Pace.DailyStarts = base.Pace.DailyStarts + 1 }), []string{"agent starts a day"}},
		{"more agents", with(func(c *config.Config) { c.Pace.MaxAgents = base.Pace.MaxAgents + 1 }), []string{"agents at once"}},
	} {
		got := PaceLooser(base, c.now)
		if len(got) != len(c.want) {
			t.Errorf("%s: %q", c.name, got)
			continue
		}
		for i, w := range c.want {
			if !strings.HasPrefix(got[i], "Looser: ") || !strings.Contains(got[i], w) {
				t.Errorf("%s: %q, want %q", c.name, got[i], w)
			}
		}
	}
	off := with(func(c *config.Config) { c.Merging.Enabled = false })
	if got := PaceLooser(off, base); len(got) != 1 || !strings.Contains(got[0], "Mergepace merges") {
		t.Errorf("merging on: %q", got)
	}
}
