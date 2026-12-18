package route

import (
	"slices"
	"strings"
	"time"
)

// CachedPull is one open pull request as the router last saw it: plain
// facts, no git host types.
type CachedPull struct {
	Number int
	Author string // who opened it, as the git host names them
	// Agent: it was opened by an account the repository lists as an agent.
	Agent  bool
	Opened time.Time // zero if unknown
	Files  []string  // the files it changes
	Branch string    // its branch, "" if unknown
}

// maxCachedPulls bounds what CachedOpenPulls returns.
const maxCachedPulls = 1000

// CachedOpenPulls lists repo's open pull requests from the snapshot cached
// within CacheFor, and when it was read. ok is false when nothing is cached.
// It never calls the git host. The result is a copy, ordered by number, at
// most maxCachedPulls long.
func (r *Router) CachedOpenPulls(repo string) (pulls []CachedPull, at time.Time, ok bool) {
	s := r.cachedSnapshot(repo)
	if s == nil {
		return nil, time.Time{}, false
	}
	for _, f := range s.inFlight {
		if f.PR == 0 || f.fork {
			continue
		}
		pulls = append(pulls, CachedPull{Number: f.PR, Author: f.author, Agent: f.listed, Opened: f.opened, Files: slices.Clone(f.Paths), Branch: f.Branch})
	}
	slices.SortFunc(pulls, func(a, b CachedPull) int { return a.Number - b.Number })
	if len(pulls) > maxCachedPulls {
		pulls = pulls[:maxCachedPulls]
	}
	return pulls, s.at, true
}

// CachedHasForks reports whether the snapshot cached for repo within
// CacheFor holds an open pull request from a fork, which CachedOpenPulls
// leaves out. It is false when nothing is cached. It never calls the git
// host.
func (r *Router) CachedHasForks(repo string) bool {
	s := r.cachedSnapshot(repo)
	if s == nil {
		return false
	}
	for _, f := range s.inFlight {
		if f.PR != 0 && f.fork {
			return true
		}
	}
	return false
}

// CachedRepos lists the repositories with a snapshot cached within
// CacheFor, in the spelling they were cached under (lower case).
func (r *Router) CachedRepos() []string {
	ttl := r.CacheFor
	if ttl == 0 {
		ttl = time.Minute
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	if r.cache != nil {
		now := r.now()
		r.cache.Range(func(k string, s *snapshot) bool {
			if now.Sub(s.at) < ttl {
				out = append(out, strings.ToLower(k))
			}
			return true
		})
	}
	slices.Sort(out)
	return out
}
