package web

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Whether Mergepace already re-ran a pull request's stopped CI on a head
// (ci.rerun_stopped_on_pulls, #6227). Stuck says "Mergepace runs it again
// once." only when it didn't. The re-run saves a claim keyed by the head
// (stoppedRerunHeadKey) next to the one keyed by the run, so a restart,
// an eviction from memory or another server copy reads the same answer.

// stoppedRerunHeadKey is the saved key (EventOnce) of a stopped run of
// head that Mergepace asked to run again.
func stoppedRerunHeadKey(head string) string {
	return "rerun-stopped-head:" + strings.ToLower(head)
}

// eventOnceReader is the optional part of EventOnce that reads a key
// without claiming it (store.DB.SeenEventOnce).
type eventOnceReader interface {
	SeenEventOnce(ctx context.Context, repo, key string, now time.Time) (bool, error)
}

// stoppedRerunReadWait caps the read of one saved re-run, so a slow
// database can't hold the page: past it the answer is "already re-run".
const stoppedRerunReadWait = 2 * time.Second

// firstStoppedRerun is RerunStoppedPull's saved claim (first) for a
// stopped run: it claims the run (key), and once that is won it also saves
// the head's key, for every copy and restart (Router.RerunStoppedPull
// notes it in this copy's memory). It says whether the run was won.
func (s *Server) firstStoppedRerun(repo, key, head string) bool {
	if !s.firstEventOnce(repo, key) {
		return false
	}
	if head != "" {
		s.firstEventOnce(repo, stoppedRerunHeadKey(head))
	}
	return true
}

// stoppedRerunDone says whether Mergepace already asked for a stopped run
// of head to run again. It fails closed: when the saved answer can't be
// read, it says true, so Stuck says "Run it again." and never promises a
// re-run that may not come. Without a database, this copy's memory is the
// whole answer, as for every other saved claim. A saved true is kept in
// memory, so the database is read again only while the answer is no.
func (s *Server) stoppedRerunDone(ctx context.Context, repo, head string) bool {
	if head == "" || s.Router.StoppedRerunAsked(repo, head) {
		return true
	}
	if s.EventOnce == nil {
		return false // no database: memory only
	}
	db, ok := s.EventOnce.(eventOnceReader)
	if !ok {
		return true // can't be read: fail closed
	}
	ctx, cancel := context.WithTimeout(ctx, stoppedRerunReadWait)
	defer cancel()
	seen, err := db.SeenEventOnce(ctx, repo, stoppedRerunHeadKey(head), s.Now())
	if errors.Is(err, ErrNoDatabase) {
		return false // not connected: memory only, as without a database
	}
	if err != nil {
		s.Log.Warn("stuck: couldn't read whether a stopped CI run was re-run; saying to run it again", "repo", repo, "err", err)
		return true
	}
	if seen {
		s.Router.NoteStoppedRerun(repo, head)
	}
	return seen
}
