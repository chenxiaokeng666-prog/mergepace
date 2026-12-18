package web

import (
	"strings"
	"time"
)

// activeKeep is how many repositories with webhook activity are remembered.
const activeKeep = 200

type activeRepo struct {
	name string
	at   time.Time
}

// touch notes webhook activity on repo.
func (s *Server) touch(repo string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		s.active = map[string]activeRepo{}
	}
	s.active[strings.ToLower(repo)] = activeRepo{name: repo, at: s.Now()}
	for len(s.active) > activeKeep {
		var oldest string
		for k, a := range s.active {
			if oldest == "" || a.at.Before(s.active[oldest].at) {
				oldest = k
			}
		}
		delete(s.active, oldest)
	}
}
