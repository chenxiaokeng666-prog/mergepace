package sim

// The facts the merge rules check saves in the database (Config.Checks),
// kept in memory and shared by the copies, as the database is: the sweep's
// facts (what each open pull request was last checked on), which a restarted
// copy reads to skip a check an earlier copy made (#3697), and the posted
// checks, which it reads to know what is on the head. They merge as the
// store's do: the later time wins.

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/mergepace/mergepace/internal/store"
)

type memSweepFacts struct {
	mu    sync.Mutex
	repos map[string]store.SweepRepo
	pulls map[string]map[int]store.SweepPull
}

func newMemSweepFacts() *memSweepFacts {
	return &memSweepFacts{repos: map[string]store.SweepRepo{}, pulls: map[string]map[int]store.SweepPull{}}
}

func (f *memSweepFacts) SweepFacts(_ context.Context, repo string, most int) (store.SweepRepo, []store.SweepPull, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := strings.ToLower(repo)
	r, ok := f.repos[key]
	if !ok {
		return store.SweepRepo{}, nil, nil
	}
	var out []store.SweepPull
	for _, p := range f.pulls[key] {
		if len(out) < most {
			out = append(out, p)
		}
	}
	return r, out, nil
}

func (f *memSweepFacts) SaveSweepFacts(_ context.Context, b store.SweepBatch) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b.ForgetAllPulls {
		f.pulls = map[string]map[int]store.SweepPull{}
	}
	for _, s := range b.Saves {
		key := strings.ToLower(s.Repo)
		r := f.repos[key]
		r.Found = true
		if s.Active.After(r.Active) {
			r.Active = s.Active
		}
		if s.Listed.After(r.Listed) {
			r.Listed, r.Busy = s.Listed, s.Busy
		}
		f.repos[key] = r
		if f.pulls[key] == nil {
			f.pulls[key] = map[int]store.SweepPull{}
		}
		for _, p := range s.Pulls {
			cur := f.pulls[key][p.Number]
			cur.Number = p.Number
			if p.CheckedAt.After(cur.CheckedAt) {
				cur.Head, cur.CheckedAt, cur.CISince, cur.Failed = p.Head, p.CheckedAt, p.CISince, p.Failed
			}
			if p.EventAt.After(cur.EventAt) {
				cur.EventAt = p.EventAt
			}
			f.pulls[key][p.Number] = cur
		}
		if s.OpenKnown {
			for n := range f.pulls[key] {
				if !slices.Contains(s.Open, n) {
					delete(f.pulls[key], n)
				}
			}
		}
	}
	return nil
}

type memPosted struct {
	mu   sync.Mutex
	rows map[string]store.PostedCheck
}

func (m *memPosted) SavePostedCheck(_ context.Context, c store.PostedCheck) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]store.PostedCheck{}
	}
	m.rows[prKey(c.Repo, c.PR)] = c
	return nil
}

func (m *memPosted) PostedCheckOf(_ context.Context, repo string, pr int) (store.PostedCheck, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.rows[prKey(repo, pr)]
	return c, ok, nil
}
