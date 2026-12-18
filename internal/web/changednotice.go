package web

import "github.com/mergepace/mergepace/internal/store"

// What other server copies tell this one on store.ChangedChannel (#3510):
// the notices make this copy read what changed when told, and the timers
// that polled for it become a backstop (levels.CheckBackstop,
// github.DropBackstop) while the notices arrive.

// ChangedNotified is told each payload on store.ChangedChannel. An unknown
// payload is ignored: the backstop reads cover it.
func (s *Server) ChangedNotified(payload string) {
	switch payload {
	case store.ChangedSettings:
		s.levels.cache.Wake()
	case store.ChangedRepoIDs:
		if s.RepoIDs != nil {
			s.RepoIDs.Wake()
		}
	}
}

// ChangedListening says the notices arrive (after each (re)connection):
// what changed meanwhile is read at once, then only every backstop.
func (s *Server) ChangedListening() { s.changedListening(true) }

// ChangedLost says the notices stopped: the settings version and dropped
// repository IDs are read at their short intervals again until they arrive.
func (s *Server) ChangedLost() { s.changedListening(false) }

func (s *Server) changedListening(on bool) {
	s.levels.cache.Listening(on)
	if s.RepoIDs != nil {
		s.RepoIDs.Listening(on)
	}
}
