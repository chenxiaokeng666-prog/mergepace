package web

import (
	"fmt"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/stuck"
)

// stallAfter is how long a pull request must be stuck before repo_status
// says the repository stalls while no agent works (#6458).
const stallAfter = time.Hour

// stallLine is repo_status's held line while no agent works and pull
// requests have been stuck for stallAfter or longer: "No agent is working
// while 13 pull requests are stuck, the oldest for 7 hours. Stuck lists what
// each needs." The pace reason counts only merged pull requests, so without
// it the board could read as on time through a stall (#6458). "" when an
// agent works or nothing has been stuck that long.
func stallLine(agents int, items []stuck.Item, now time.Time) string {
	if agents > 0 {
		return ""
	}
	seen := map[string]bool{}
	var oldest time.Time
	for _, it := range items {
		if !strings.HasPrefix(it.Ref, "PR #") || it.Since.IsZero() || now.Sub(it.Since) < stallAfter || seen[it.Ref] {
			continue
		}
		seen[it.Ref] = true
		if oldest.IsZero() || it.Since.Before(oldest) {
			oldest = it.Since
		}
	}
	if len(seen) == 0 {
		return ""
	}
	what := fmt.Sprintf("%d pull requests are stuck", len(seen))
	if len(seen) == 1 {
		what = "1 pull request is stuck"
	}
	hours := max(int(now.Sub(oldest).Round(time.Hour)/time.Hour), 1)
	since := fmt.Sprintf("%d hours", hours)
	if hours == 1 {
		since = "1 hour"
	}
	return fmt.Sprintf("No agent is working while %s, the oldest for %s. Stuck lists what each needs.", what, since)
}
