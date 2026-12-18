package web

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/route"
)

// failingHeads is a host with n agent pull requests #1…#n, heads h1…hn,
// each with a kept failing decision.
func failingHeads(t *testing.T, n int) *dispatchHost {
	t.Helper()
	h := newDispatchHost(t)
	h.people = true
	h.set(func() {
		for i := 1; i <= n; i++ {
			h.pulls = append(h.pulls, agentPull(i, fmt.Sprintf("h%d", i), -time.Hour))
			h.bodies[i] = fmt.Sprintf("Closes #%d", 100+i)
		}
	})
	for i := 1; i <= n; i++ {
		h.app.keepAnswer(answer(i, fmt.Sprintf("h%d", i), github.ChecksFailing, mergerule.ReviewerAgent, false))
	}
	return h
}

// lostJobs is a failed run's jobs when its runner was lost: one step
// passed, one was still running.
const lostJobs = `{"total_count":1,"jobs":[{"status":"completed","conclusion":"failure","steps":[{"status":"completed","conclusion":"success"},{"status":"in_progress","conclusion":null}]}]}`

// memFailedTests is the part of route.QuarantineStore failedJobs uses, kept
// in memory (the database in production).
type memFailedTests struct {
	route.QuarantineStore // the rest of the store: never called here
	mu                    sync.Mutex
	saved                 map[int64][]string
}

func (m *memFailedTests) SaveFailedTests(_ context.Context, _ string, id int64, tests []string, _ bool, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saved == nil {
		m.saved = map[int64][]string{}
	}
	m.saved[id] = tests
	return nil
}

func (m *memFailedTests) FailedTests(_ context.Context, _ string, id int64) ([]string, bool, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.saved[id]
	return t, len(t) > 0, ok, nil
}
