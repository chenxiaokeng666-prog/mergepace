package web

import (
	"context"
	"time"

	"github.com/mergepace/mergepace/internal/stats"
)

// MergedPulls is route.Router.MergedPulls over the stats rows the server's
// database keeps: only what the merge ceiling reads (merged pull requests,
// their time in each part). It reads usage when asked, as it is set once the
// database is connected; without stats rows it answers ErrNoDatabase, and
// the ceiling stays unknown.
func MergedPulls(usage func() UsageStore) func(ctx context.Context, repo string, from, to time.Time) ([]stats.Pull, error) {
	return func(ctx context.Context, repo string, from, to time.Time) ([]stats.Pull, error) {
		st, ok := usage().(StatsStore)
		if !ok {
			return nil, ErrNoDatabase
		}
		rows, err := st.StatsPulls(ctx, []string{repo}, from, to)
		if err != nil {
			return nil, err
		}
		out := make([]stats.Pull, 0, len(rows))
		for _, r := range rows {
			p := stats.Pull{Repo: r.Repo, PR: r.PR, Opened: r.Opened, Ended: r.Ended, Outcome: r.Outcome,
				Seconds: map[string]float64{}, Started: map[string]int{}}
			for name, part := range r.Parts {
				p.Seconds[name] = float64(part.Seconds)
				p.Started[name] = part.Starts
			}
			out = append(out, p)
		}
		return out, nil
	}
}
