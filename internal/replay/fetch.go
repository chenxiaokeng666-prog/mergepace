package replay

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"
)

// Limits that keep the kept lists small (design: scalable). A repository
// keeps at most maxKeptPulls pull requests (more and its next read is in
// full), and at most maxKeptRepos repositories are kept (the least recently
// read goes first). A repository's list with its changed files can take
// tens of megabytes, and the server has 512 MiB: 20 lists cover the
// repositories being read now (a dropped one comes back from its saved
// copy, or is read in full once).
const (
	maxKeptPulls = 5000
	maxKeptRepos = 20
	// keptDays is how far back a kept list goes at most: the longest
	// period the Report shows is 30 days, so a pull request closed before
	// this can't be in any report.
	keptDays = 31
	// readOverlap is how much earlier than the previous read's start a
	// new read looks, so a pull request the host listed late isn't missed.
	readOverlap = 2 * time.Minute
)

// Store keeps each repository's pull requests between reads (Cache), so a
// read asks the host only for what changed since the last one. The zero
// value is ready to use and safe for concurrent use. It lives in memory: a
// restart reads in full once.
type Store struct {
	mu    sync.Mutex
	repos map[string]*Cache
	tick  uint64 // counts For calls: the order of use, for eviction
}

// For returns repo's Cache, made on first use.
func (s *Store) For(repo string) *Cache {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tick++
	if c, ok := s.repos[repo]; ok {
		c.used = s.tick
		return c
	}
	if s.repos == nil {
		s.repos = map[string]*Cache{}
	}
	if len(s.repos) >= maxKeptRepos {
		oldest, oldestAt := "", uint64(0)
		for k, c := range s.repos {
			if oldest == "" || c.used < oldestAt {
				oldest, oldestAt = k, c.used
			}
		}
		delete(s.repos, oldest)
	}
	c := &Cache{used: s.tick}
	s.repos[repo] = c
	return c
}

// Cache is one repository's kept pull requests. The 3-, 7-, 14- and 30-day
// reports of the repository share it: each cuts its own period out of the
// one list.
type Cache struct {
	used uint64 // Store.tick at the last For; guarded by Store.mu

	// readMu is held while the list is brought up to date, so reads of
	// several periods at once make one set of calls, not one each.
	readMu sync.Mutex
	// filesMu is held while changed files are read, for the same reason.
	filesMu sync.Mutex

	mu sync.Mutex // guards what follows
	// from: every pull request updated at or after it is in pulls.
	from time.Time
	// readAt is when the last read started; zero means nothing is kept.
	readAt time.Time
	pulls  map[int]*kept
}

// kept is a pull request as last read, with its files.
type kept struct {
	pr Pull
	// filesFor is the UpdatedAt the files were read at; hasFiles is false
	// until they have been read once. After a change the old files stay
	// until the new ones are read.
	filesFor time.Time
	hasFiles bool
}

// Basics is FetchBasics that asks the host only for pull requests updated since
// the previous read (of any period) when it can, and for the runs of [from, to)
// as always. A read that can't use the kept list (the first, after a
// restart, or one that goes back further than the list does) reads the whole
// period and keeps the result. The returned Data's pull requests carry the
// files known so far; Files reads the missing ones.
func (c *Cache) Basics(ctx context.Context, h Host, owner, name string, from, to time.Time, progress Progress) (Data, error) {
	if progress == nil {
		progress = func(string) {}
	}
	d := Data{Repo: owner + "/" + name, From: from, To: to}
	repo, err := h.Repo(ctx, owner+"/"+name)
	if err != nil {
		return d, err
	}
	d.DefaultBranch, d.RepoID = repo.DefaultBranch, repo.ID

	progress("Reading pull requests")
	if err := c.update(ctx, h, d.RepoID, from, to); err != nil {
		return d, err
	}
	c.mu.Lock()
	for _, k := range c.pulls {
		p := k.pr
		if !keepInWindow(p, from, to) {
			continue
		}
		p.Files = slices.Clone(p.Files)
		d.Pulls = append(d.Pulls, p)
		if !k.hasFiles {
			d.FilesPending = true
		}
	}
	c.mu.Unlock()
	sortPulls(d.Pulls)

	progress("Reading CI runs")
	runs, err := h.RunsBetween(ctx, d.RepoID, "", from, to)
	if err != nil {
		return d, err
	}
	d.Runs = runs
	return d, nil
}

// update brings the kept list up to date for a read going back to from.
// started is when the read began (its "to"), the point the next read goes on from.
func (c *Cache) update(ctx context.Context, h Host, repoID string, from, started time.Time) error {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	c.mu.Lock()
	usable := !c.readAt.IsZero() && !from.Before(c.from)
	since, lastFrom := from, c.from
	if usable {
		since = c.readAt.Add(-readOverlap)
	}
	c.mu.Unlock()

	changes, err := h.ChangesBetween(ctx, repoID, since, started)
	if err != nil {
		return err // the kept list stays as it was
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if !usable {
		c.pulls = map[int]*kept{}
		lastFrom = from
	}
	for _, ch := range changes {
		p := Pull{Change: ch}
		old := c.pulls[p.Number]
		if old != nil && old.pr.Updated.Equal(p.Updated) {
			continue // not changed since it was read
		}
		k := &kept{pr: p}
		if old != nil {
			// Keep the files until the new ones are read.
			k.pr.Files, k.filesFor, k.hasFiles = old.pr.Files, old.filesFor, old.hasFiles
		}
		c.pulls[p.Number] = k
	}
	c.from, c.readAt = lastFrom, started
	c.evict(started)
	return nil
}

// evict drops pull requests no report can show any more, and everything
// when the list has grown past its cap. Call with c.mu held.
func (c *Cache) evict(now time.Time) {
	if len(c.pulls) > maxKeptPulls {
		// Too many to keep: this read uses them, the next reads in full.
		c.readAt = time.Time{}
		return
	}
	cut := now.Add(-keptDays * 24 * time.Hour)
	for n, k := range c.pulls {
		if !k.pr.Closed.IsZero() && k.pr.Closed.Before(cut) {
			delete(c.pulls, n)
		}
	}
	if c.from.Before(cut) {
		c.from = cut
	}
}

// Files is FetchFiles for the kept list: it reads the changed files only of
// pull requests not read before or changed since, and fills d's pull
// requests from the list. It leaves d as it was if it fails.
func (c *Cache) Files(ctx context.Context, h Host, d *Data, progress Progress) error {
	if progress == nil {
		progress = func(string) {}
	}
	c.filesMu.Lock()
	defer c.filesMu.Unlock()

	type todo struct {
		number int
		at     time.Time
	}
	var need []todo
	c.mu.Lock()
	for _, p := range d.Pulls {
		if k := c.pulls[p.Number]; k != nil && (!k.hasFiles || !k.filesFor.Equal(k.pr.Updated)) {
			need = append(need, todo{p.Number, k.pr.Updated})
		}
	}
	c.mu.Unlock()

	for i, t := range need {
		if i%10 == 0 {
			progress(fmt.Sprintf("Reading changed files: %d of %d pull requests", i, len(need)))
		}
		files, err := changedPaths(ctx, h, d.RepoID, t.number)
		if err != nil {
			return err
		}
		c.mu.Lock()
		if k := c.pulls[t.number]; k != nil {
			k.pr.Files, k.filesFor, k.hasFiles = files, t.at, true
		}
		c.mu.Unlock()
	}

	pulls := make([]Pull, len(d.Pulls))
	copy(pulls, d.Pulls)
	c.mu.Lock()
	for i := range pulls {
		if k := c.pulls[pulls[i].Number]; k != nil {
			pulls[i].Files = slices.Clone(k.pr.Files)
		}
	}
	c.mu.Unlock()
	d.Pulls, d.FilesPending = pulls, false
	return nil
}

// keepInWindow reports whether p was open at some point in [from, to).
func keepInWindow(p Pull, from, to time.Time) bool {
	return p.Created.Before(to) && (p.Closed.IsZero() || !p.Closed.Before(from))
}

// sortPulls puts the most recently updated first, as the host lists them.
func sortPulls(ps []Pull) {
	sort.SliceStable(ps, func(i, j int) bool {
		if !ps[i].Updated.Equal(ps[j].Updated) {
			return ps[i].Updated.After(ps[j].Updated)
		}
		return ps[i].Number > ps[j].Number
	})
}

// Len is how many repositories have a kept list.
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.repos)
}
