package usage

import "github.com/mergepace/mergepace/internal/config"

// WeightsFor is the weights row for a report's source, from the server's
// .mergepace.yml (usage.weights): each weight comes from the source's own
// row, else from the "default" row, else from DefaultWeights. Source names
// are free strings; no vendor is named here. cfg must be the server's
// config, never a repository's: a repository's .mergepace.yml must not set
// weights.
func WeightsFor(source string, cfg config.Config) Weights {
	w := DefaultWeights()
	rows := cfg.Usage.Weights
	over(&w, rows[config.DefaultSource])
	if source != "" && source != config.DefaultSource {
		over(&w, rows[source])
	}
	return w
}

// over sets in w each weight that row sets.
func over(w *Weights, row config.UsageWeights) {
	for _, x := range []struct {
		from *float64
		to   *float64
	}{
		{row.Read, &w.Read}, {row.CacheWrite, &w.CacheWrite}, {row.CacheRead, &w.CacheRead},
		{row.Written, &w.Written}, {row.Reasoning, &w.Reasoning},
	} {
		if x.from != nil {
			*x.to = *x.from
		}
	}
}
