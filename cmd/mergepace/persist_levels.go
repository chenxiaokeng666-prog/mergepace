package main

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/store"
)

// The one-time copy of today's settings into levels
// (docs/design/projects/README.md, "Moving today's settings across"; #207).

// levelsOn is the switch from repo_settings to levels: on since the
// release that also moves the Settings and Rules pages' reads and writes to
// levels (build step 6, #210), so there is never a moment where the pages
// write one place and decisions read another. With it on, the copy runs at
// startup, and each server copy reads levels once it sees levels_migration
// done (levelsSwitch); from then on the saved row (repo_settings) keeps
// only the settings levels don't hold, and its copies of the others stay as
// they were at the copy, for a rollback. Turned off, the copy doesn't run
// and nothing reads levels.
const levelsOn = true

const (
	// levelsCopyTries is how many failed tries a repository gets before the
	// copy gives it up (with an audit entry), keeping its repo_settings row.
	levelsCopyTries = 10
	// levelsCopyLock is the advisory lock the copy runs under, so two server
	// copies never copy together.
	levelsCopyLock = "levels copy"
	// levelsCopyPause is the wait between two repositories' reads of the code
	// host, so a server with many repositories doesn't read them all at once.
	levelsCopyPause = 200 * time.Millisecond
	// levelsCopyRetry is about how long the copy waits for the database
	// before trying again at start.
	levelsCopyRetry = time.Minute
)

// levelsCopy copies every repository's saved settings (repo_settings) to its
// repository level, once, at startup.
type levelsCopy struct {
	db *store.DB
	// base is the server's settings (.mergepace.yml).
	base config.Config
	// host is the code host's name ("github.com"), the first part of a
	// repository's level key.
	host string
	// getRepo reads a repository's stable IDs and owner from the code host.
	getRepo func(ctx context.Context, owner, name string) (github.Repo, error)
	pause   time.Duration // between two repositories
	version string        // the binary's, written with levels_migration
	log     *slog.Logger
}

// levelsCopyResult is what one run did.
type levelsCopyResult struct {
	Done     bool // levels_migration is written (now or before)
	Ran      bool // this run held the lock and went through the repositories
	Copied   int  // repositories copied by this run
	Settings int  // settings written by this run
	Failed   int  // repositories that failed this time (tried again at the next start)
	GaveUp   int  // repositories given up by this run
	Later    int  // repositories left for a later start, no try counted
	// Retried is how many repositories given up before this run tried
	// again; the ones it copied count in Copied too.
	Retried int
}

// run copies what isn't copied yet. It returns at once when the copy is
// done, or when another server copy holds the lock (Ran false). A repository
// the code host definitely can't read (not found, not installed, refused
// with a 403 or 451, IDs missing or another repository's), whose ID
// couldn't be looked up, or whose saved row this version can't read, counts
// one failed try; after levelsCopyTries it is given up. A 5xx, or another
// error about one read, leaves that repository for a later start with no
// try counted (Later), and the others go on. A stop that affects every
// repository (ctx ended, the rate limit, a 401, the network, the database)
// ends the run with an error and counts nothing: the next start goes on
// from there. levels_migration is written once every repository is copied
// or given up.
//
// A repository given up before stays in force from its saved row
// (store.StoredChain.Kept, #2838) and is tried again at each start, also
// once the copy is done, when its row is readable: copied, it is no longer
// given up; otherwise it stays given up, with no try counted.
func (c levelsCopy) run(ctx context.Context) (levelsCopyResult, error) {
	var res levelsCopyResult
	done, err := c.db.LevelsCopied(ctx)
	if err != nil {
		return res, err
	}
	if done {
		res.Done = true
		if ok, err := c.anyGivenUp(ctx); err != nil || !ok {
			return res, err
		}
	}
	lock, ok, err := c.db.TryLoopLock(ctx, levelsCopyLock)
	if err != nil || !ok {
		return res, err
	}
	defer lock.Unlock()
	// Another copy may have finished between the check and the lock.
	if res.Done, err = c.db.LevelsCopied(ctx); err != nil {
		return res, err
	}
	res.Ran = true
	rows, _, bad, err := c.db.LoadSettingsRows(ctx)
	if err != nil {
		return res, err
	}
	progress, err := c.db.LevelsCopyProgress(ctx)
	if err != nil {
		return res, err
	}
	// Tries given up before tries were linked to their rows' IDs follow
	// their rows through a rename from now on.
	if err := c.db.LinkGivenUp(ctx); err != nil {
		return res, err
	}
	givenUp, err := c.db.GivenUpRows(ctx)
	if err != nil {
		return res, err
	}
	// retry is each given-up repository's try, by the name its saved row
	// has now (another one after a rename).
	retry := make(map[string]string, len(givenUp))
	for tried, now := range givenUp {
		retry[now] = tried
	}
	names := make([]string, 0, len(rows)+len(bad))
	for name := range rows {
		names = append(names, name)
	}
	for _, name := range bad {
		names = append(names, strings.ToLower(name))
	}
	slices.Sort(names)
	names = slices.Compact(names)
	pending, first := 0, true
	for _, name := range names {
		p := progress[name]
		tried, again := retry[name]
		if !again && (p.Copied || p.GivenUp || res.Done) {
			// Copied, or done; or given up under this name but not this
			// row's try (that row was renamed away: it is retried under
			// its new name, and this row is another repository's).
			continue
		}
		if again {
			row, readable := rows[name]
			if !readable || row.Unreadable {
				continue // still can't be read: kept as it is, fail closed
			}
		}
		if !first && c.pause > 0 {
			select {
			case <-ctx.Done():
				return res, ctx.Err()
			case <-time.After(c.pause):
			}
		}
		first = false
		row, readable := rows[name]
		if again {
			// Copied under the name its try was saved as, so the try is
			// marked copied.
			n, later, why, err := c.one(ctx, tried, row, readable)
			if err != nil {
				return res, err
			}
			res.Retried++
			if !later && why == "" {
				res.Copied++
				res.Settings += n
				c.log.Info("levels: moved a repository's saved settings given up before", "repo", name)
				continue
			}
			c.log.Info("levels: still can't move a repository's saved settings given up before; they stay in force as saved", "repo", name, "why", why)
			continue
		}
		n, later, why, err := c.one(ctx, name, row, readable)
		if err != nil {
			return res, err
		}
		if later {
			res.Later++
			pending++
			continue
		}
		if why == "" {
			res.Copied++
			res.Settings += n
			continue
		}
		tries, gaveUp, err := c.db.LevelsCopyFailed(ctx, name, c.levelKey(row), why, levelsCopyTries)
		if err != nil {
			return res, err
		}
		if gaveUp {
			res.GaveUp++
			c.log.Warn("levels: gave up moving a repository's saved settings; they are kept as they were", "repo", name, "tries", tries, "why", why)
			continue
		}
		res.Failed++
		pending++
		c.log.Warn("levels: couldn't move a repository's saved settings; trying again at the next start", "repo", name, "tries", tries, "why", why)
	}
	if pending == 0 && !res.Done {
		if _, err := c.db.MarkLevelsCopied(ctx, res.Settings, c.version); err != nil {
			return res, err
		}
		res.Done = true
	}
	c.log.Info("levels: moved saved settings", "repos", res.Copied, "settings", res.Settings, "failed", res.Failed, "given_up", res.GaveUp, "retried", res.Retried, "later", res.Later, "done", res.Done)
	return res, nil
}

// anyGivenUp reports whether the copy gave any repository up that it hasn't
// copied since and whose saved row is still there to try again.
func (c levelsCopy) anyGivenUp(ctx context.Context) (bool, error) {
	if err := c.db.LinkGivenUp(ctx); err != nil {
		return false, err
	}
	rows, err := c.db.GivenUpRows(ctx)
	return len(rows) > 0, err
}

// one copies one repository. later is true when it isn't copied this run
// but that isn't a definite answer about it and counts no try: the code
// host answered with a 5xx or an error that isn't about the repository.
// Without later, why is "" when it was copied (or was before), else why it
// failed, in words, as one failed try. err is a stop that affects every
// repository (ctx ended, the rate limit, a 401, the network, the database):
// it ends the run and counts nothing.
//
// The copy runs once fillIDs has looked every saved name up, so a row
// still without a repository ID is one whose lookup failed: a failed try,
// never copied, since the code host answers an old name with the renamed
// repository and reading it now could copy a stale row onto the live one.
// A row whose ID matches but whose name the code host gives otherwise now
// (a rename fillIDs didn't see) is copied under the current name: the ID
// says which repository it was saved for, and only one row in force can
// carry it (repo_settings_repo_id).
func (c levelsCopy) one(ctx context.Context, name string, row store.SavedSettings, readable bool) (written int, later bool, why string, err error) {
	if !readable || row.Unreadable {
		return 0, false, "its saved settings can't be read by this version of Mergepace", nil
	}
	st := row.Settings
	full := st.Repo
	if full == "" {
		full = name
	}
	owner, repoName, ok := strings.Cut(full, "/")
	if !ok || owner == "" || repoName == "" {
		return 0, false, "its name isn't owner/name", nil
	}
	if st.RepoID == settings.RepoIDGone {
		return 0, false, "the repository these settings were saved for is gone", nil
	}
	if st.Host != "" && st.Host != c.host {
		return 0, false, "these settings were saved for a repository on another code host", nil
	}
	r, err := c.getRepo(ctx, owner, repoName)
	if ctx.Err() != nil {
		return 0, false, "", ctx.Err()
	}
	if err != nil && copyStopsAll(err) {
		return 0, false, "", err
	}
	notFound := errors.Is(err, github.ErrNoRepo) || errors.Is(err, ghapp.ErrNotInstalled) || isStatus(err, 404)
	refused := isStatus(err, 403) || isStatus(err, 451)
	if err != nil && !notFound && !refused {
		// A 5xx or another error about this read: not a definite answer,
		// so it waits for the next start with no try counted, and the
		// other repositories go on.
		c.log.Warn("levels: couldn't read a repository from the code host; trying again at the next start", "repo", name, "err", err)
		return 0, true, "", nil
	}
	if st.RepoID == "" {
		// Read only to tell a code host that isn't answering (above, no
		// try) from this row's own lookup failing.
		return 0, false, "Mergepace couldn't look up which repository these settings were saved for", nil
	}
	switch {
	case notFound:
		return 0, false, "the code host can't find it, or Mergepace can't see it", nil
	case refused:
		// A refusal for this repository only (an organization's SAML or
		// IP allow list, a legal block): the rate limit is a
		// *github.RateLimitError, stopped above.
		var ge *github.Error
		errors.As(err, &ge)
		return 0, false, "the code host refused to read it (" + strconv.Itoa(ge.Status) + ")", nil
	case r.ID == 0 || r.Owner.ID == 0 || r.Owner.Login == "" || r.FullName == "":
		return 0, false, "the code host didn't give its IDs", nil
	case r.Owner.Kind() == "":
		return 0, false, "the code host didn't say whether an organization or an account owns it", nil
	}
	id := strconv.FormatInt(r.ID, 10)
	if st.RepoID != id {
		return 0, false, "another repository has this name now", nil
	}
	if !strings.EqualFold(r.FullName, full) {
		c.log.Info("levels: the code host gives this repository another name now; moving its saved settings under that name", "repo", name, "now", r.FullName)
	}
	repo := store.Repository{Host: c.host, OwnerID: strconv.FormatInt(r.Owner.ID, 10), RepoID: id, OwnerLogin: r.Owner.Login, Name: r.FullName}
	lvl, err := levels.Copy(levels.Ref{Kind: levels.Repo, ID: store.RepoKey(repo.Host, repo.RepoID), Name: r.FullName}, st, c.base)
	if err != nil {
		return 0, false, err.Error(), nil
	}
	written, _, err = c.db.CopyRepoLevel(ctx, name, repo, r.Owner.Kind(), lvl)
	if errors.Is(err, store.ErrLevelCopiedFromAnother) {
		return 0, false, "another saved row was moved to this repository already", nil
	}
	return written, false, "", err
}

// copyStopsAll reports whether a read of the code host failed in a way that
// affects every repository, so the copy stops for now and counts nothing:
// the rate limit, Mergepace's token refused (401), or the network.
func copyStopsAll(err error) bool {
	var rl *github.RateLimitError
	var ne net.Error
	return errors.As(err, &rl) || isStatus(err, 401) || errors.As(err, &ne)
}

// levelKey is the repository level a saved row's audit entries go to: its
// repository's, when the row knows the ID, else "" (the name only).
func (c levelsCopy) levelKey(row store.SavedSettings) string {
	id := row.Settings.RepoID
	if id == "" || id == settings.RepoIDGone || (row.Settings.Host != "" && row.Settings.Host != c.host) {
		return ""
	}
	return store.RepoKey(c.host, id)
}

// isStatus reports whether err is the code host answering with status.
func isStatus(err error, status int) bool {
	var ge *github.Error
	return errors.As(err, &ge) && ge.Status == status
}

// copyLevels runs the copy once this start, when the switch is on: it waits
// for the database (main runs it once fillIDs has looked every saved name
// up, so saved rows have the repository IDs they can get), then runs once (retrying only stops that weren't a
// repository's, such as the database being down). A repository that failed
// is tried again at the next start.
func (p *persister) copyLevels(ctx context.Context, c levelsCopy) {
	if !p.levels.on || c.host == "" || c.getRepo == nil {
		return // off (main sets it from levelsOn), or no code host to read the IDs from
	}
	for {
		wait := levelsCopyRetry/2 + time.Duration(rand.Int64N(int64(levelsCopyRetry)))
		if db := p.conn.Load(); db != nil && p.ready() {
			c.db = db
			res, err := c.run(ctx)
			if err == nil {
				if res.Done {
					p.levels.done.Store(true)
				}
				return
			}
			if ctx.Err() != nil {
				return
			}
			p.log.Warn("levels: moving saved settings stopped; trying again soon", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// levelsSwitch is the per-copy switch: this server copy reads levels only
// once the switch is on and it has seen levels_migration done; until then it
// reads repo_settings as today. Once seen, it stays on for this copy.
type levelsSwitch struct {
	on   bool
	done atomic.Bool
}

// read reports whether this copy reads levels now. copied reads whether the
// copy is done (store.DB.LevelsCopied); an error counts as not yet.
func (s *levelsSwitch) read(ctx context.Context, copied func(context.Context) (bool, error)) bool {
	if !s.on {
		return false
	}
	if s.done.Load() {
		return true
	}
	if copied == nil {
		return false
	}
	if ok, err := copied(ctx); err == nil && ok {
		s.done.Store(true)
		return true
	}
	return false
}

// levelsMoving reports whether repo's saved settings are still being moved
// to levels (web.Server.UseLevelsMoving): the switch is on, this copy
// hasn't seen the copy done, repo has a saved row, and the copy hasn't
// moved it or given it up yet. Once the copy is done nothing is moving. A
// repository with no saved row has nothing to move. An error (no database)
// is the caller's to refuse on.
func (p *persister) levelsMoving(ctx context.Context, repo string) (bool, error) {
	if !p.levels.on || p.levels.done.Load() {
		return false, nil
	}
	if p.app == nil || p.app.Settings == nil {
		return false, nil
	}
	if _, saved := p.app.Settings.Get(repo); !saved {
		return false, nil
	}
	db := p.conn.Load()
	if db == nil {
		return false, errors.New("the database isn't connected")
	}
	if p.readLevels(ctx) {
		return false, nil // done meanwhile
	}
	settled, err := db.RepoLevelSettled(ctx, repo)
	return !settled, err
}

// readLevels reports whether this server copy reads settings from levels
// (levelsSwitch). Always false while levelsOn is off.
func (p *persister) readLevels(ctx context.Context) bool {
	var copied func(context.Context) (bool, error)
	if db := p.conn.Load(); db != nil {
		copied = db.LevelsCopied
	}
	return p.levels.read(ctx, copied)
}
