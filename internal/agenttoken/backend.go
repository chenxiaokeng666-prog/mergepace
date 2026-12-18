package agenttoken

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"slices"
	"time"
)

// Backend keeps the keys in a database every server copy shares (#917), so
// a key made on one copy works on the others and a key cancelled on one is
// refused on every copy at its next check. store.Keys is the PostgreSQL
// one. Each method is one short write or read; none keeps a lock between
// calls.
type Backend interface {
	// Insert adds t unless a key with its nonce is there already (then it
	// does nothing). It counts the limits over the keys of every copy, in
	// the same transaction and under a lock for t's LimitKey: MaxPerRepo
	// (ErrRepoFull), MaxLiveStarts and MaxRecentStarts (ErrTooManyStarts),
	// MaxHeld (ErrServerFull).
	Insert(ctx context.Context, t Issued, now time.Time) error
	// Keys reads the keys with these nonces, expired or not; unknown ones
	// are left out.
	Keys(ctx context.Context, nonces []string) ([]Issued, error)
	// Changed reads the keys that haven't expired at now and changed after
	// since (all of them for a zero since), and the database's clock just
	// before it read them, to pass (less RefreshOverlap) as the next since.
	Changed(ctx context.Context, since, now time.Time) ([]Issued, time.Time, error)
	// Cancel cancels the key with nonce at at, unless it is cancelled
	// already (the first cancel stays), and returns it as it is now;
	// false when there's no such key.
	Cancel(ctx context.Context, nonce, by string, byID int64, at time.Time) (Issued, bool, error)
	// CancelParent cancels the start keys made under parent that aren't
	// cancelled yet and returns their nonces.
	CancelParent(ctx context.Context, parent, by string, at time.Time) ([]string, error)
	// SetLostAdmin records when an owned key's maker was first seen
	// without admin access (an earlier time already there stays; zero
	// clears it) and returns the time in force; false when there's no such
	// key.
	SetLostAdmin(ctx context.Context, nonce string, at time.Time) (time.Time, bool, error)
}

const (
	// backendTimeout bounds one Backend call made for a request.
	backendTimeout = 5 * time.Second
	// RefreshOverlap is how far before the last read's clock Refresh reads
	// again, so a change whose transaction began before that read but
	// finished after it isn't missed.
	RefreshOverlap = 2 * time.Minute
	// fullRefreshEvery is how often Refresh reads every key, not only the
	// changed ones.
	fullRefreshEvery = 30 * time.Minute
	// listFresh is how old memory's copy of the keys may be when a list
	// (Live, All) is read: older, the list reads the changes first. Lists
	// read the database only when asked for, so an idle server lets a
	// database that sleeps when unused sleep.
	listFresh = 30 * time.Second
	// writeQueuedLimit bounds one writeQueued run in all (UseBackend runs
	// it at startup, while the caller may hold its own lock): what is left
	// then is written by a later Refresh.
	writeQueuedLimit = 15 * time.Second
)

// ErrUnavailable: the keys in the database can't be read or written right
// now. It also matches ErrNotRead, so callers answer "try again in a
// minute" and a key is never let through on a guess.
var ErrUnavailable = errors.New("access keys can't be read from the database right now; try again in a minute")

// unavailable wraps a Backend failure (not a refusal) as ErrUnavailable.
func unavailable(err error) error {
	if err == nil || errors.Is(err, ErrRepoFull) || errors.Is(err, ErrTooManyStarts) || errors.Is(err, ErrServerFull) {
		return err
	}
	return backendErr{err}
}

// backendErr is an error from unavailable: its text is ErrUnavailable's,
// and it wraps the Backend's error for the logs.
type backendErr struct{ err error }

func (b backendErr) Error() string   { return ErrUnavailable.Error() + " (" + b.err.Error() + ")" }
func (b backendErr) Unwrap() []error { return []error{b.err, ErrUnavailable, ErrNotRead} }

// LimitKey is the key t counts under for MaxPerRepo or the start key caps
// (in lower case): its repository, for a worker key its first one, and
// for a start key "start:" and its repository. A Backend counts and locks
// by it.
func LimitKey(t Issued) string { return repoKey(t.Repo, t.Kind, t.Repos) }

// UseBackend moves the registry onto b: it reads every key b holds and
// merges them as Restore does (keys made or cancelled here meanwhile stay
// to be saved), ends WaitForSaved, and from then on every key made,
// cancelled or checked goes to b. Memory keeps a copy of the keys for
// lists (Live, All, Get), brought up to date by Refresh. Once on b, it
// stays: a second call does nothing.
func (r *Registry) UseBackend(ctx context.Context, b Backend, now time.Time) error {
	if r == nil || b == nil {
		return nil
	}
	r.mu.Lock()
	on := r.be != nil
	r.mu.Unlock()
	if on {
		return nil
	}
	list, clock, err := b.Changed(ctx, time.Time{}, now)
	if err != nil {
		return err
	}
	r.mu.Lock()
	if r.be != nil {
		r.mu.Unlock()
		return nil
	}
	r.restoreLocked(list)
	r.be, r.synced, r.fullAt, r.readAt, r.refreshed = b, clock, now, time.Now(), now
	r.mu.Unlock()
	r.writeQueued(ctx)
	return nil
}

// writeQueued writes to the Backend the cancels still queued after the
// first read (their key wasn't in it: another copy saved it after the read
// began), so every copy refuses those keys. It tries only those no write
// was answered for yet, stops at the first failed write and after
// writeQueuedLimit in all: RefreshCount runs it again while any are left.
// A cancel the Backend has no key for yet stays queued, not to be written
// again: the key gets it when a check or Refresh reads it here, and the
// next save writes it.
func (r *Registry) writeQueued(ctx context.Context) {
	r.mu.Lock()
	be, limit := r.be, r.writeLimit
	var nonces []string
	for n, q := range r.cancelQueue {
		if q.write {
			nonces = append(nonces, n)
		}
	}
	r.mu.Unlock()
	if be == nil || len(nonces) == 0 {
		return
	}
	if limit <= 0 {
		limit = writeQueuedLimit
	}
	ctx, stop := context.WithTimeout(ctx, limit)
	defer stop()
	for _, nonce := range nonces {
		if ctx.Err() != nil {
			return // out of time: the rest stays to write
		}
		r.mu.Lock()
		q, ok := r.cancelQueue[nonce]
		r.mu.Unlock()
		if !ok || !q.write {
			continue // its key was read meanwhile
		}
		cctx, cancel := context.WithTimeout(ctx, backendTimeout)
		got, found, err := be.Cancel(cctx, nonce, q.by, q.byID, q.at)
		cancel()
		if err != nil {
			return // the rest stays to write: the next Refresh tries again
		}
		r.mu.Lock()
		if found {
			r.mergeLocked(got) // got is cancelled: it takes the cancel off the queue
		} else if q, ok := r.cancelQueue[nonce]; ok {
			q.write = false
			r.cancelQueue[nonce] = q
		}
		r.mu.Unlock()
	}
}

// partOf is ctx with half the time left before its deadline, so a step
// run with it leaves the caller time for what follows; ctx's own deadline
// (none: none) otherwise.
func partOf(ctx context.Context) (context.Context, context.CancelFunc) {
	d, ok := ctx.Deadline()
	if !ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, time.Until(d)/2)
}

// freshen runs Refresh before a list is read when memory's copy is older
// than listFresh. One list at a time reads; the others, and every list
// while the Backend can't be read, use memory's copy as it is.
func (r *Registry) freshen(now time.Time) {
	r.mu.Lock()
	if r.be == nil || r.waiting || r.refreshing || time.Since(r.readAt) < listFresh {
		r.mu.Unlock()
		return
	}
	r.refreshing = true
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), backendTimeout)
	err := r.Refresh(ctx, now)
	cancel()
	r.mu.Lock()
	r.refreshing = false
	if err != nil {
		r.readAt = time.Now() // not again at once: the next list after listFresh tries
	}
	r.mu.Unlock()
}

// Refresh brings the keys held in memory up to date with the Backend's
// (other copies' keys and cancels), for lists; a check always reads its
// key from the Backend itself. It reads only the keys changed since the
// last read, and every key every fullRefreshEvery. Launchers removed while
// the Backend couldn't be reached (CancelCIStarts) have their CI start
// keys cancelled at the next full read, and saved by the next save. It
// does nothing before UseBackend.
func (r *Registry) Refresh(ctx context.Context, now time.Time) error {
	_, err := r.RefreshCount(ctx, now)
	return err
}

// RefreshCount is Refresh, and reports how many keys held here it changed
// the repository of: a key read for the first time with its repository's
// ID, or one whose ID (or code host) another copy, or a fill in the
// database, changed since. Logs of a repository ID fill count it. Before
// it reads, it writes the queued cancels UseBackend (or an earlier
// Refresh) couldn't write (writeQueued).
func (r *Registry) RefreshCount(ctx context.Context, now time.Time) (int, error) {
	if r == nil {
		return 0, nil
	}
	r.mu.Lock()
	be, since := r.be, r.synced
	full := since.IsZero() || now.Sub(r.fullAt) >= fullRefreshEvery || r.ciGone != nil || r.ciGoneAll != nil
	// A full read forgets the keys held before it that it doesn't return
	// (their rows are gone), except those waiting for a save then or now:
	// one saved while the read runs may be missing from it (#1749).
	var before map[string]bool
	if full && be != nil {
		before = make(map[string]bool, len(r.byNonce))
		for n := range r.byNonce {
			_, dirty := r.dirty[n]
			before[n] = !dirty
		}
	}
	r.mu.Unlock()
	if be == nil {
		return 0, nil
	}
	// Queued cancels not written yet go first, so every copy refuses
	// their keys now, not after this copy's next save. They get only part
	// of the caller's time, so slow writes leave the read below time to
	// run.
	wctx, wstop := partOf(ctx)
	r.writeQueued(wctx)
	wstop()
	from := time.Time{}
	if !full {
		from = since.Add(-RefreshOverlap)
	}
	list, clock, err := be.Changed(ctx, from, now)
	if err != nil {
		return 0, err
	}
	r.mu.Lock()
	ids := 0
	// The queue's length before the merge, only to tell whether merging
	// the read keys took a queued cancel off it: then a cancel may need
	// saving, and Changed is called. Counted after writeQueued ran: the
	// keys it merged took their cancel off the queue already, and aren't
	// counted in n below. That is right: their cancel came from the
	// Backend, so they have nothing left to save. n also counts the keys
	// applyCIGoneLocked changed; n only asks for a save, through Changed.
	queued := len(r.cancelQueue)
	for _, t := range list {
		old, had := r.byNonce[t.Nonce]
		var before Issued
		if had {
			before = *old
		}
		r.mergeLocked(t)
		if after := r.byNonce[t.Nonce]; after != nil && !sameRepoIDs(before, *after) {
			ids++
		}
	}
	n := 0
	if full {
		r.forgetMissingLocked(before, list, now)
		r.fullAt = now
		n = r.applyCIGoneLocked()
	}
	n += queued - len(r.cancelQueue) // queued cancels its keys got
	r.pruneQueueLocked(now)
	r.synced, r.readAt = clock, time.Now()
	if now.After(r.refreshed) {
		r.refreshed = now
	}
	if len(r.byNonce) > MaxHeld {
		r.pruneLocked(now)
	}
	changed := r.Changed
	r.mu.Unlock()
	if n > 0 && changed != nil {
		changed()
	}
	return ids, nil
}

// forgetMissingLocked forgets the keys a full read (list, of the keys not
// expired at now) didn't return, so lists stop showing a key whose row is
// gone: only those in before marked saved (held and with no change waiting
// before the read), still held with none waiting, and not expired at now.
// A check would refuse such a key anyway (load). A read of MaxHeld keys
// may have been cut short (the Backend returns at most that many), so it
// forgets nothing.
func (r *Registry) forgetMissingLocked(before map[string]bool, list []Issued, now time.Time) {
	if len(list) >= MaxHeld {
		return
	}
	read := make(map[string]bool, len(list))
	for _, t := range list {
		read[t.Nonce] = true
	}
	for n, saved := range before {
		if !saved || read[n] {
			continue
		}
		t, held := r.byNonce[n]
		if !held || !now.Before(t.Expires) {
			continue
		}
		if _, dirty := r.dirty[n]; dirty {
			continue
		}
		r.forgetLocked(n)
	}
}

// sameRepoIDs reports whether a and b are bound to the same repositories
// by ID (code host and IDs; names aside).
func sameRepoIDs(a, b Issued) bool {
	return a.Host == b.Host && a.RepoID == b.RepoID && slices.Equal(a.RepoIDs, b.RepoIDs)
}

// KeepFreshEvery is about how often KeepFresh reads the keys other server
// copies changed (each wait is between half and one and a half of it, so
// copies started together don't read together).
const KeepFreshEvery = 5 * time.Minute

// KeepFresh runs Refresh about every every (KeepFreshEvery when 0 or less)
// until ctx ends, so memory follows other copies' keys without anyone
// opening a page: the claims can tell who made another copy's key
// (Held), and launchers removed while the database couldn't be written
// have their CI start keys cancelled at the next full read, on every
// copy. Each read is of the keys changed since the last one (all of them
// every fullRefreshEvery). It does nothing before UseBackend. A read that
// fails is logged once, until one works again. In requests mode
// (MERGEPACE_BACKGROUND) RefreshDue takes its place.
func (r *Registry) KeepFresh(ctx context.Context, every time.Duration, now func() time.Time, log *slog.Logger) {
	if r == nil {
		return
	}
	if every <= 0 {
		every = KeepFreshEvery
	}
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	failing := false
	for {
		t := time.NewTimer(every/2 + rand.N(every))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		rctx, cancel := context.WithTimeout(ctx, backendTimeout)
		err := r.Refresh(rctx, now())
		cancel()
		switch {
		case err != nil && !failing && ctx.Err() == nil:
			failing = true
			log.Warn("access keys: couldn't read other server copies' changes; trying again in a few minutes", "err", err)
		case err == nil && failing:
			failing = false
			log.Info("access keys: other server copies' changes are read again")
		}
	}
}

// RefreshJobName names the job that keeps the keys held here up to date
// with other server copies' in requests mode (MERGEPACE_BACKGROUND,
// #4895): a server-wide job (one pair, repository ""), run by RefreshDue.
// The server registers it as a duework.Job (this package can't import
// duework: the store it uses imports this package).
const RefreshJobName = "access-keys-refresh"

// RefreshDue is the refresh job's Run (duework.Job.Run's signature): in
// requests mode the scheduler calls it instead of KeepFresh's timer. It
// runs Refresh once and is next due KeepFreshEvery later, KeepFresh's pace.
// A read that fails is returned, so the scheduler backs it off and logs
// it; meanwhile each check refreshes first when the last refresh is older
// than KeepFreshEvery (Registry.Requests), so a key cancelled on another
// copy stops working here no later than it does with KeepFresh.
func (r *Registry) RefreshDue(ctx context.Context, _ string, now time.Time) (time.Time, error) {
	rctx, cancel := context.WithTimeout(ctx, backendTimeout)
	err := r.Refresh(rctx, now)
	cancel()
	return now.Add(KeepFreshEvery), err
}

// refreshIfStale runs Refresh inside a check in requests mode
// (Registry.Requests) when the last one that worked is KeepFreshEvery or
// more before now, so no timer is needed to keep up with other copies:
// without one, the keys held here are never older than they are with
// KeepFresh. One check at a time refreshes; the others wait for it and
// then find the keys fresh. A refresh that fails refuses the key for now
// (ErrUnavailable: fail closed). Outside requests mode, before UseBackend
// and while saved keys aren't read yet, it does nothing.
func (r *Registry) refreshIfStale(ctx context.Context, now time.Time) error {
	if r == nil || !r.Requests {
		return nil
	}
	stale := func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.be != nil && !r.waiting && now.Sub(r.refreshed) >= KeepFreshEvery
	}
	if !stale() {
		return nil
	}
	r.inCheck.Lock()
	defer r.inCheck.Unlock()
	if !stale() {
		return nil // another check refreshed meanwhile
	}
	rctx, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()
	return unavailable(r.Refresh(rctx, now))
}

// backend is the Backend in use, or nil (memory only, or not read yet).
func (r *Registry) backend() Backend {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.waiting {
		return nil
	}
	return r.be
}

// load reads c's key, and a start key's worker key, from the Backend into
// memory, so the check that follows sees what every copy did. Without a
// Backend it does nothing; when the Backend can't be read, the key is
// refused for now (ErrUnavailable). A key held here that the Backend no
// longer has (its row is gone: a database restored from an older backup,
// or made again) is forgotten, so the check refuses it with ErrNotListed
// as it would after a restart (fail closed); one made here whose first
// save hasn't happened yet is refused for now (ErrUnavailable) until the
// save writes it.
func (r *Registry) load(ctx context.Context, c Claims) error {
	be := r.backend()
	if be == nil {
		return nil
	}
	nonces := []string{c.Nonce}
	if c.Kind == KindStart && !c.noWorker() && c.Parent != "" {
		nonces = append(nonces, c.Parent)
	}
	// Which of them wait for a save before the read: one saved while the
	// read runs may be missing from it, yet is in the Backend now (#1749).
	r.mu.Lock()
	unsaved := r.unsavedLocked(nonces)
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()
	list, err := be.Keys(ctx, nonces)
	if err != nil {
		return unavailable(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// The queue's length before the merge, only to tell whether merging
	// the read keys took a queued cancel off it: then a cancel may need
	// saving, and Changed is called.
	queued := len(r.cancelQueue)
	for _, t := range list {
		r.mergeLocked(t)
	}
	if changed := r.Changed; changed != nil && len(r.cancelQueue) < queued {
		defer func() { go changed() }() // a queued cancel to save
	}
	for _, n := range nonces {
		if slices.ContainsFunc(list, func(t Issued) bool { return t.Nonce == n }) {
			continue
		}
		t, held := r.byNonce[n]
		if !held {
			continue
		}
		if _, dirty := r.dirty[n]; dirty {
			if t.Cancelled.IsZero() {
				return unavailable(errNotSaved)
			}
			continue // cancelled here: the check refuses it as cancelled
		}
		if unsaved[n] {
			continue // saved while the read ran: the Backend has it now
		}
		r.forgetLocked(n)
	}
	return nil
}

// unsavedLocked is which of nonces are held here with a change not saved
// yet (nil when none are).
func (r *Registry) unsavedLocked(nonces []string) map[string]bool {
	var out map[string]bool
	for _, n := range nonces {
		if _, dirty := r.dirty[n]; dirty {
			if out == nil {
				out = map[string]bool{}
			}
			out[n] = true
		}
	}
	return out
}

// forgetLocked drops the key with nonce from memory: the Backend no longer
// has it.
func (r *Registry) forgetLocked(nonce string) {
	t, ok := r.byNonce[nonce]
	if !ok {
		return
	}
	r.unlistLocked(t)
	k := LimitKey(*t)
	if left := slices.DeleteFunc(r.byRepo[k], func(n string) bool { return n == nonce }); len(left) > 0 {
		r.byRepo[k] = left
	} else {
		delete(r.byRepo, k)
	}
	delete(r.byNonce, nonce)
	delete(r.dirty, nonce)
	r.version++
}

// mergeLocked takes s, read from the Backend just now, into memory. A key
// not changed here since its last save becomes s (the Backend is the
// truth: another copy may have cancelled it, renamed its repository or
// cleared its maker's loss of admin), except that a cancel held here is
// never undone (it is saved again). A key changed here and not saved yet
// is merged as Restore merges it. A cancel queued for s (cancelQueue) is
// applied to it and marked to be saved.
func (r *Registry) mergeLocked(s Issued) {
	// A cancel queued for it while saved tokens weren't read applies now.
	defer r.applyQueuedLocked(s.Nonce)
	if r.byNonce == nil {
		r.byNonce, r.byRepo, r.dirty = map[string]*Issued{}, map[string][]string{}, map[string]uint64{}
	}
	r.version++
	t, ok := r.byNonce[s.Nonce]
	if !ok {
		r.putLocked(s)
		return
	}
	if _, dirty := r.dirty[s.Nonce]; dirty {
		r.restoreOneLocked(t, s)
		return
	}
	old := *t
	r.moveLocked(t, s.Nonce, func() { *t = s })
	fillShown(t)
	if !old.Cancelled.IsZero() && s.Cancelled.IsZero() {
		t.Cancelled, t.CancelledBy, t.CancelledByID = old.Cancelled, old.CancelledBy, old.CancelledByID
		r.changedLocked(s.Nonce)
	}
}

// issuedFrom is the record kept for the token c, just made.
func issuedFrom(c Claims) Issued {
	return Issued{Nonce: c.Nonce, Repo: c.Repo, By: c.By, Owned: c.Owned, Kind: c.Kind, Role: c.Role,
		Repos: append([]string(nil), c.Repos...), Parent: c.Parent, MakerID: c.ID, Group: c.Group,
		Host: c.Host, RepoID: c.RepoID, RepoIDs: append([]string(nil), c.RepoIDs...), Shown: shownID(c.Nonce),
		Issued: time.Unix(c.Issued, 0).UTC(), Expires: time.Unix(c.Expires, 0).UTC()}
}
