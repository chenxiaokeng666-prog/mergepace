package settings

import (
	"fmt"

	"github.com/mergepace/mergepace/internal/config"
)

// PaceLooser is the "Looser:" lines for the settings in force going from
// was to now on what the Rules page's "Set for you" changes (ui design,
// "Rules and settings without typing"): more agent starts a day, more
// agents at once, or Mergepace merging again. Fewer starts or agents, and
// turning merging off, are never looser. Nil when nothing gets looser.
func PaceLooser(was, now config.Config) []string {
	var out []string
	if now.Pace.DailyStarts > was.Pace.DailyStarts {
		out = append(out, fmt.Sprintf("Looser: up to %d agent starts a day, instead of %d.", now.Pace.DailyStarts, was.Pace.DailyStarts))
	}
	if now.Pace.MaxAgents > was.Pace.MaxAgents {
		out = append(out, fmt.Sprintf("Looser: up to %d agents at once, instead of %d.", now.Pace.MaxAgents, was.Pace.MaxAgents))
	}
	if now.Merging.Enabled && !was.Merging.Enabled {
		out = append(out, "Looser: Mergepace merges the agents' pull requests these rules allow once tests pass, instead of leaving them to an agent.")
	}
	return out
}
