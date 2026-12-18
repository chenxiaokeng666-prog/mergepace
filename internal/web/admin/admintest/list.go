// Package admintest is the admin page's list of organizations in memory,
// for tests of the page (internal/web/admin) and of the server around it.
package admintest

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/mergepace/mergepace/internal/orglimits"
	"github.com/mergepace/mergepace/internal/store"
)

// List is the admin page's list of organizations and their use of the limits, in memory.
type List struct {
	Mu    sync.Mutex
	Orgs  []store.OrgRow // by name
	Today int
	Use   map[string]orglimits.Counts
	Down  bool
	// Agents are the agents holding a claim, by organization; agentsDown
	// fails AgentsByOrg alone.
	Agents     map[string]int
	AgentsDown bool
	// Limits are the limits OrgsPage was asked for; Asked the
	// organizations AgentsByOrg was asked about.
	Limits []int
	Asked  [][]string
}

func (f *List) AgentsByOrg(_ context.Context, orgs []string, _ time.Time) (map[string]int, error) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	if f.Down || f.AgentsDown {
		return nil, fmt.Errorf("down")
	}
	f.Asked = append(f.Asked, orgs)
	out := map[string]int{}
	for _, o := range orgs {
		if n, ok := f.Agents[o]; ok {
			out[o] = n
		}
	}
	return out, nil
}

func (f *List) OrgsPage(_ context.Context, after string, limit int) ([]store.OrgRow, bool, error) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	if f.Down {
		return nil, false, fmt.Errorf("down")
	}
	f.Limits = append(f.Limits, limit)
	var out []store.OrgRow
	for _, o := range f.Orgs {
		if o.Org > after {
			out = append(out, o)
		}
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

func (f *List) NewOrgsOn(context.Context, time.Time) (int, error) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	if f.Down {
		return 0, fmt.Errorf("down")
	}
	return f.Today, nil
}

func (f *List) OrgUse(_ context.Context, orgs []string, _ time.Time) (map[string]orglimits.Counts, error) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	out := map[string]orglimits.Counts{}
	for _, o := range orgs {
		if c, ok := f.Use[o]; ok {
			out[o] = c
		}
	}
	return out, nil
}
