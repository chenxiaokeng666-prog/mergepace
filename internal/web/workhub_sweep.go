package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/orglimits"
	"github.com/mergepace/mergepace/internal/usage"
)

// sweepTick is the gap between sweeps (sweepEvery; a variable so a test can
// shorten it).
var sweepTick = sweepEvery

// sweepLoop sweeps every sweepTick until stop closes. It sweeps once the
// database is on (DatabaseReady; a server without that field set counts as
// ready), so nothing is read before then; the first sweep after that
// (at the next tick if the database came on after the loop began) picks up
// the starts from before a restart.
func (s *Server) sweepLoop(stop chan struct{}) {
	t := time.NewTicker(sweepTick)
	defer t.Stop()
	for {
		if s.DatabaseReady == nil || s.DatabaseReady() {
			s.sweepWorkerStarts(context.Background())
		}
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}

// SweepJobName names the work hub sweep's job on the due-work scheduler.
const SweepJobName = "work-hub-sweep"

// registerSweepJob registers the sweep as a server-wide job on the
// scheduler, once, when requests mode wants it and the scheduler is there:
// WorkerKind and UseDueWork each call it, whichever comes second does it.
func (s *Server) registerSweepJob() error {
	s.hub.mu.Lock()
	if !s.hub.jobWanted || s.hub.jobAdded || s.Due == nil {
		s.hub.mu.Unlock()
		return nil
	}
	s.hub.jobAdded = true
	s.hub.mu.Unlock()
	return s.Due.Register(duework.Job{Name: SweepJobName, Run: s.sweepJob})
}

// sweepJob is the sweep's run: the same sweep as sweepLoop's, once the
// database is on, and next due after the same gap, spread like a wait.
func (s *Server) sweepJob(ctx context.Context, _ string, now time.Time) (time.Time, error) {
	if s.DatabaseReady == nil || s.DatabaseReady() {
		s.sweepWorkerStarts(ctx)
	}
	return now.Add(spreadWait(now, sweepTick)), nil
}

// sweepWorkerStarts takes back answers nobody confirmed within ackWithin
// (offered again, or failed after launcher.MaxOffers), offers the waiting
// starts to waiting workers (an offered start waits for one as long as it
// takes), and every healthEvery sweeps reads which worker keys are held
// for silent starts. A failed start lets the dispatcher decide again.
func (s *Server) sweepWorkerStarts(ctx context.Context) {
	ws := s.workerStarts()
	if ws == nil {
		return // no database store: the steps below read it too, so they wait with this one
	}
	ctx, cancel := context.WithTimeout(ctx, sweepEvery)
	defer cancel()
	h := &s.hub
	now := s.Now()
	kick := map[string]string{}
	back, err := ws.ExpireAnswers(ctx, now.Add(-ackWithin), fmt.Sprintf("Offered to %d waiting workers; none confirmed in time.", launcher.MaxOffers), now)
	if errors.Is(err, ErrNoDatabase) {
		// Not connected yet (just after a start) or for now: nothing here
		// can be read, so the whole sweep, held keys included, runs on the
		// next tick, without a warning.
		return
	}
	if err != nil {
		s.Log.Warn("taking back unconfirmed starts", "err", err)
	}
	h.mu.Lock()
	h.init()
	for _, st := range back {
		if h.endedAnswer(st.ID, now) {
			h.endedAnswerLRU().Delete(st.ID) // its wait had ended: not the worker's fault
		} else {
			h.missed(st.Holder, now) // no offers to it for a while
		}
		if st.Offer == launcher.OfferFailed {
			kick[strings.ToLower(st.Repo)] = st.Repo
		}
	}
	// Only the repositories a worker waits for on this copy, one read each:
	// offered starts nobody here can take don't use up the cap (the store's
	// maxSweep) of the repositories that can.
	if h.clashes != nil {
		stale := map[string]bool{}
		h.clashes.Range(func(k string, at time.Time) bool {
			if now.Sub(at) > clashForget {
				stale[k] = true
			}
			return true
		})
		h.clashes.DeleteFunc(func(k string) bool { return stale[k] })
	}
	h.pruneLocked(nil, now)
	waitedFor := h.sweepBatch()
	h.mu.Unlock()
	// This copy is alive: the other copies count its waits.
	s.seeCopy(ctx, now)
	// The starts taken back go to a wait here at once, or else to the
	// other server copies (the worker that didn't confirm gets none for a
	// while: missed).
	for _, st := range back {
		if st.Offer == launcher.OfferOffered {
			s.offerOrNotify(ctx, ws, st)
		}
	}
	for _, repo := range waitedFor {
		offered, err := ws.OfferedStarts(ctx, []string{repo})
		if errors.Is(err, ErrNoDatabase) {
			break // the next tick tries again
		}
		if err != nil {
			s.Log.Warn("reading the starts waiting for a worker", "repo", repo, "err", err)
			continue
		}
		for _, st := range offered {
			s.offerStart(ctx, ws, st)
		}
	}
	h.mu.Lock()
	h.sweeps++
	health := h.sweeps%healthEvery == 1 || h.heldDue
	h.mu.Unlock()
	if health {
		s.readHeld(ctx, ws, now)
		s.expireWaits(ctx, now)
	}
	for _, repo := range kick {
		s.Launch.kick(repo)
	}
}

// sweepBatch picks at most sweepRepos waited-for repositories, in order,
// going on after the last one of the previous sweep (h.mu held).
//
// It sorts every waited-for repository on each sweep (every 10 s). That is
// cheap up to about 1,000 repositories (well under a millisecond); past
// that, keep the sorted list and sort again only when the set changes.
func (h *workHub) sweepBatch() []string {
	all := make([]string, 0, len(h.perRepo))
	for repo := range h.perRepo {
		all = append(all, repo)
	}
	sort.Strings(all)
	i := sort.SearchStrings(all, h.sweepCursor)
	if i < len(all) && all[i] == h.sweepCursor {
		i++
	}
	if i >= len(all) {
		i = 0
	}
	n := min(sweepRepos, len(all))
	batch := make([]string, 0, n)
	for k := 0; k < n; k++ {
		batch = append(batch, all[(i+k)%len(all)])
	}
	if n > 0 {
		h.sweepCursor = batch[n-1]
	}
	return batch
}

// readHeld reads the worker keys whose last silentMax confirmed starts
// never called Mergepace: their waits are answered with the problem.
func (s *Server) readHeld(ctx context.Context, ws WorkerStarts, now time.Time) {
	h := &s.hub
	// The code host's and the accounts' holds are read either way: a
	// failing read of the silent keys doesn't keep them from starting or
	// ending.
	defer s.readAccountHeld(ctx, now)
	defer s.readHostHeld(ctx, now)
	keys, err := ws.SilentWorkerKeys(ctx, now.Add(-silentSince), now.Add(-silentFor), silentMax)
	if errors.Is(err, ErrNoDatabase) {
		h.mu.Lock()
		h.heldDue = true // read again on the next tick, without a warning
		h.mu.Unlock()
		return // the silent holds stay as they were
	}
	if err != nil {
		s.Log.Warn("reading silent access keys", "err", err)
		return // the silent holds stay as they were
	}
	held := make(map[string]bool, len(keys))
	for _, k := range keys {
		held[k] = true
	}
	fast, fastOK := s.readFastHeld(ctx, now)
	h.mu.Lock()
	if !fastOK {
		fast = h.fastHeld // a failing read keeps what was held
	}
	for k := range fast {
		held[k] = true
	}
	h.held, h.fastHeld, h.heldDue = held, fast, false
	h.mu.Unlock()
}

// readHostHeld reads the worker keys whose runs hit the code host's API
// limit and keeps those still waiting at now. The database decides every
// hold noted before the read began, so a lifted one (a later report with
// another end, an ignored report) ends here; a hold this copy noted while
// the read ran (hostLimited) stays when it ends later, so it isn't lost.
// On an error the holds stay as they were.
func (s *Server) readHostHeld(ctx context.Context, now time.Time) {
	r, ok := s.Launch.Store.(CodeHostKeys)
	if !ok {
		return
	}
	h := &s.hub
	h.mu.Lock()
	mark := h.hostSeq
	h.mu.Unlock()
	keys, err := r.CodeHostLimitedKeys(ctx, now.Add(-usage.MaxCodeHostWait))
	if err != nil {
		if !errors.Is(err, ErrNoDatabase) {
			s.Log.Warn("reading the access keys that hit the code host's limit", "err", err)
		}
		return
	}
	held := make(map[string]time.Time, len(keys))
	for k, until := range keys {
		if now.Before(until) {
			held[k] = until
		}
	}
	h.mu.Lock()
	for k, seq := range h.hostNoted {
		if seq <= mark {
			delete(h.hostNoted, k) // the database has it now
			continue
		}
		if until := h.hostHeld[k]; now.Before(until) && until.After(held[k]) {
			held[k] = until
		}
	}
	h.hostHeld = held
	h.mu.Unlock()
}

// accountKeysSince is how far back a worker key's starts tie it to the
// account they called in as.
const accountKeysSince = 24 * time.Hour

// readAccountHeld holds, until their accounts' holds end, the worker keys
// whose starts in the last day called in as an account whose pull
// requests and comments reached GitHub's secondary-limit hold
// (AccountWritesHeld). It reads the database only while an account is
// held. On an error the holds stay as they were.
func (s *Server) readAccountHeld(ctx context.Context, now time.Time) {
	h := &s.hub
	accts := h.writes.Held(now)
	if len(accts) == 0 {
		h.mu.Lock()
		h.acctHeld = nil
		h.mu.Unlock()
		return
	}
	r, ok := s.Launch.Store.(AccountKeys)
	if !ok {
		// Nothing can tie a key to an account: no key is held for one.
		h.mu.Lock()
		h.acctHeld = nil
		h.mu.Unlock()
		return
	}
	logins := make([]string, 0, len(accts))
	for l := range accts {
		logins = append(logins, l)
	}
	sort.Strings(logins)
	keys, err := r.KeysCalledInAs(ctx, logins, now.Add(-accountKeysSince))
	if err != nil {
		if !errors.Is(err, ErrNoDatabase) {
			s.Log.Warn("reading the access keys of accounts near GitHub's limit on new content", "err", err)
		}
		return
	}
	held := make(map[string]time.Time, len(keys))
	for k, ls := range keys {
		for _, l := range ls {
			if until := accts[strings.ToLower(l)]; until.After(held[k]) {
				held[k] = until
			}
		}
	}
	h.mu.Lock()
	h.acctHeld = held
	h.mu.Unlock()
}

// workerRowID is the worker launcher's ID for repo, role and tier: the
// same on every server copy and every restart.
func workerRowID(repo, role, tier string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(repo) + "|" + role + "|" + tier))
	return "w-" + hex.EncodeToString(sum[:6])
}

// ensureWorkerRows makes the worker launchers a waiting worker serves, the
// first time, and asks the dispatcher to look at those repositories.
func (s *Server) ensureWorkerRows(ctx context.Context, w *waiter) {
	if s.Launch.Store == nil || s.Launch.Sealer == nil {
		return
	}
	for repo := range w.repos {
		var existing map[string]bool // read once per repository, when needed
		for tier := range w.tiers {
			id := workerRowID(repo, w.key.Role, tier)
			s.hub.mu.Lock()
			known := s.hub.rows[id]
			s.hub.mu.Unlock()
			if known {
				continue
			}
			if existing == nil {
				ls, err := s.Launch.Store.RepoLaunchers(ctx, repoCase(w.key.Repos, repo))
				if err != nil {
					s.Log.Warn("reading worker launchers", "repo", repo, "err", err)
					break
				}
				existing = map[string]bool{}
				s.hub.mu.Lock()
				for _, l := range ls {
					existing[l.ID] = true
					s.hub.noteID(l.RepoID, l.Repo)
				}
				s.hub.mu.Unlock()
			}
			if existing[id] {
				// Already there (maybe paused by someone): left as it is.
				s.hub.mu.Lock()
				s.hub.rows[id] = true
				s.hub.mu.Unlock()
				continue
			}
			name := repoCase(w.key.Repos, repo)
			ref, ok := s.repoRef(ctx, name)
			if !ok {
				// Made when the ID can be read: the worker waits again.
				s.Log.Warn("making a worker launcher: the repository's ID can't be read", "repo", name)
				continue
			}
			s.hub.mu.Lock()
			s.hub.noteID(ref.ID, name)
			s.hub.mu.Unlock()
			l := launcher.Launcher{ID: id, Repo: name, Host: ref.Host, RepoID: ref.ID, Kind: launcher.KindWorker, Role: launcher.Role(w.key.Role),
				Tier: tier, Created: s.Now().UTC(), CreatedBy: "Mergepace (a worker waited)"}
			// Never used (workers need no secret), but sealed as every
			// launcher's is: with its organization's key on a hosted server.
			sealed, err := s.Launch.Sealer.SealOrg(ctx, orglimits.OrgOf(l.Repo), l.ID, newLauncherSecret())
			if err != nil {
				s.Log.Warn("making a worker launcher: its secret can't be sealed", "repo", l.Repo, "err", err)
				continue
			}
			l.Sealed = sealed
			if err := s.Launch.Store.SaveLauncher(ctx, l); err != nil {
				s.Log.Warn("making a worker launcher", "repo", l.Repo, "err", err)
				continue
			}
			s.hub.mu.Lock()
			s.hub.rows[id] = true
			s.hub.mu.Unlock()
		}
		s.Launch.kick(repoCase(w.key.Repos, repo))
	}
}

func repoCase(repos []string, lower string) string {
	for _, r := range repos {
		if strings.EqualFold(r, lower) {
			return r
		}
	}
	return lower
}
