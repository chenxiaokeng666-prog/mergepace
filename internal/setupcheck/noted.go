package setupcheck

import (
	"context"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/listcache"
)

// repoOwner is the owner of a repository (the part before "/", lower case):
// the group its unsaved notes are kept under.
func repoOwner(repo string) string {
	owner, _, _ := strings.Cut(strings.ToLower(repo), "/")
	return owner
}

// Noted is what Mergepace noted itself about a repository when it happened
// (#1297), kept with the repository's Setup result (Result.Noted) so every
// server copy, and a restart, read the same. Each fact has its own time;
// of two notes of one fact the newer wins. A fact never noted (zero time)
// is not read: Setup says "not read", never "done". The times come from
// each copy's own clock, so between copies a skew of a few seconds decides
// which of two near notes wins; the next note settles it.
type Noted struct {
	// CheckPosted is how Mergepace's last post of its check went: Yes
	// when it worked, No when the code host refused it; CheckPostedAt is
	// when. Only a post writes it (Setup's "check again" posts the check
	// and notes how that went). Nothing notes NotRead; one with a time
	// would read as never noted, so the host's own read stands.
	//
	// A Yes has no age limit, on purpose: it only ever stands for a post
	// that worked, and Setup acts on No alone (a refused check blocks
	// "Require it"), so an old Yes loosens nothing. The next refusal
	// notes No at once on the copy it happens on, and every copy reads it.
	CheckPosted   Check
	CheckPostedAt time.Time
	// IssueRefused is why the code host refused the last write of the
	// status issue (IssueNotAllowed, IssueIssuesOff), "" when it worked;
	// IssueAt is when. A reason this version doesn't know counts as not
	// read.
	IssueRefused string
	IssueAt      time.Time
	// RerunRefused is true when the code host refused Mergepace's last
	// re-run of main's failed jobs as not allowed (ci.rerun_failed_on_main
	// without the permission to re-run), false when the last one was
	// accepted or the permission was accepted since (the installation
	// event); RerunAt is when. Only a re-run or that event writes it:
	// nothing reads the permission on a timer.
	RerunRefused bool
	RerunAt      time.Time
	// FirstRunDone is when the repository's first run was first seen done
	// (zero: not yet), so it never shows again, whatever events age out.
	FirstRunDone time.Time
}

// The status issue's refusals as Noted keeps them.
const (
	IssueNotAllowed = "not_allowed" // the app lacks the Issues permission
	IssueIssuesOff  = "issues_off"  // the repository has issues turned off
)

// noteAgain is how long a fact noted with the same value is not saved
// again: a copy whose note is older saves it once more, so a newer note
// another copy saved meanwhile can't stand for long.
const noteAgain = time.Hour

// Merge is n with each fact of o that is newer; FirstRunDone keeps the
// earlier time.
func (n Noted) Merge(o Noted) Noted {
	if !o.CheckPostedAt.IsZero() && o.CheckPostedAt.After(n.CheckPostedAt) {
		n.CheckPosted, n.CheckPostedAt = o.CheckPosted, o.CheckPostedAt
	}
	if !o.IssueAt.IsZero() && o.IssueAt.After(n.IssueAt) {
		n.IssueRefused, n.IssueAt = o.IssueRefused, o.IssueAt
	}
	if !o.RerunAt.IsZero() && o.RerunAt.After(n.RerunAt) {
		n.RerunRefused, n.RerunAt = o.RerunRefused, o.RerunAt
	}
	if !o.FirstRunDone.IsZero() && (n.FirstRunDone.IsZero() || o.FirstRunDone.Before(n.FirstRunDone)) {
		n.FirstRunDone = o.FirstRunDone
	}
	return n
}

// Posted is CheckPosted, or NotRead when it was never noted.
func (n Noted) Posted() Check {
	if n.CheckPostedAt.IsZero() {
		return NotRead
	}
	return n.CheckPosted
}

// news is the facts of o worth saving over n: those whose value differs,
// or whose same value n noted noteAgain or more before.
func (n Noted) news(o Noted) (out Noted, some bool) {
	if !o.CheckPostedAt.IsZero() && (o.CheckPosted != n.CheckPosted || o.CheckPostedAt.Sub(n.CheckPostedAt) >= noteAgain) {
		out.CheckPosted, out.CheckPostedAt, some = o.CheckPosted, o.CheckPostedAt, true
	}
	if !o.IssueAt.IsZero() && (o.IssueRefused != n.IssueRefused || n.IssueAt.IsZero() || o.IssueAt.Sub(n.IssueAt) >= noteAgain) {
		out.IssueRefused, out.IssueAt, some = o.IssueRefused, o.IssueAt, true
	}
	if !o.RerunAt.IsZero() && (o.RerunRefused != n.RerunRefused || n.RerunAt.IsZero() || o.RerunAt.Sub(n.RerunAt) >= noteAgain) {
		out.RerunRefused, out.RerunAt, some = o.RerunRefused, o.RerunAt, true
	}
	if !o.FirstRunDone.IsZero() && n.FirstRunDone.IsZero() {
		out.FirstRunDone, some = o.FirstRunDone, true
	}
	return out, some
}

// Note keeps n, what Mergepace just noted about repo, with what is kept
// already (the newer note of each fact wins). It saves to Saved only the
// facts that changed, or whose kept note is noteAgain old, so a check
// posted on every push costs no write. A fact Saved refused is kept as
// unsaved: the next Note, or the repository's next check, saves it again,
// so a write that fails (the database not open yet at start, say) never
// loses it. A repository this copy knows is uninstalled is left out.
func (r *Runner) Note(ctx context.Context, repo string, n Noted) {
	key := strings.ToLower(repo)
	r.mu.Lock()
	if r.listed != nil && !r.listed[key] {
		r.mu.Unlock()
		return
	}
	cur := r.results[key]
	news, some := cur.Noted.news(n)
	if r.Saved != nil && !n.CheckPostedAt.IsZero() && news.CheckPostedAt.IsZero() && r.staleLocked(key) {
		// The same "check posted" as this copy remembers, which another
		// copy may have changed since: compare with what is saved, read
		// again (at most once per savedFresh), so a refusal here isn't
		// left unsaved for up to noteAgain while the database says Yes.
		// That read (up to savedTimeout, 5 s) happens while the pull
		// request's check is being posted, at most once per savedFresh
		// (15 s) for each repository.
		r.mu.Unlock()
		r.loadSaved(repo)
		r.mu.Lock()
		if r.listed != nil && !r.listed[key] {
			r.mu.Unlock()
			return
		}
		cur = r.results[key]
		news, some = cur.Noted.news(n)
	}
	pending := r.takeUnsavedLocked(key)
	if !some && pending.empty() {
		r.mu.Unlock()
		return
	}
	if some {
		if r.results == nil {
			r.results = map[string]Result{}
		}
		if cur.Repo == "" {
			cur.Repo = repo
		}
		cur.Noted = cur.Noted.Merge(news)
		r.results[key] = cur
	}
	r.mu.Unlock()
	if r.Saved == nil {
		return
	}
	save := pending.Merge(news)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), savedTimeout)
	defer cancel()
	// Checked stays zero: only the facts are saved, the rows are left.
	if err := r.Saved.SaveSetup(ctx, Result{Repo: repo, Noted: save}); err != nil {
		r.keepUnsaved(repo, save)
		r.log().Warn("setup check: couldn't save what was noted; trying again with the next note or check", "repo", repo, "err", err)
	}
}

// staleLocked reports whether key's (a lower-case repository) saved
// result was last read from or written to Saved savedFresh or more ago,
// and Saved's reads aren't off after a failure (savedOff); r.mu is held.
func (r *Runner) staleLocked(key string) bool {
	now := r.now()
	return now.Sub(r.read[key]) >= savedFresh && !now.Before(r.offTill)
}

// empty reports whether n holds no fact.
func (n Noted) empty() bool {
	return n.CheckPostedAt.IsZero() && n.IssueAt.IsZero() && n.RerunAt.IsZero() && n.FirstRunDone.IsZero()
}

// takeUnsavedLocked takes the notes Saved refused for key (lower case)
// out of r.unsaved, to be saved again; r.mu is held.
func (r *Runner) takeUnsavedLocked(key string) Noted {
	if r.unsaved == nil {
		return Noted{}
	}
	n, _ := r.unsaved.Get(key)
	r.unsaved.Delete(key)
	return n
}

// keepUnsaved keeps n, notes Saved just refused for repo, to be saved
// again; nothing when n is empty or repo is uninstalled as far as this
// copy knows. Past maxRead repositories the least recently used note of
// the organization with the most goes (bounded memory, and one
// organization's notes never push out another's; the facts stay in memory
// and are noted again when they happen).
func (r *Runner) keepUnsaved(repo string, n Noted) {
	if n.empty() {
		return
	}
	key := strings.ToLower(repo)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listed != nil && !r.listed[key] {
		return
	}
	if r.unsaved == nil {
		r.unsaved = listcache.NewLRU[string, Noted](maxRead, maxRead, repoOwner)
	}
	old, _ := r.unsaved.Get(key)
	r.unsaved.Put(key, old.Merge(n))
}

// Noted is what Mergepace noted about repo, read as Latest reads the rows
// (Saved again once savedFresh has passed). Nothing noted: the zero Noted.
func (r *Runner) Noted(repo string) Noted {
	key := strings.ToLower(repo)
	r.mu.Lock()
	stale := r.Saved != nil && r.staleLocked(key)
	r.mu.Unlock()
	if stale {
		r.loadSaved(repo)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.results[key].Noted
}

// ListedUnder is the repositories of owner (lower case) in the last listing
// of the app's repositories, at most maxRead of them; none before a listing.
// Memory only, no read: for an event that names an account, not each of its
// repositories.
func (r *Runner) ListedUnder(owner string) []string {
	prefix := strings.ToLower(owner) + "/"
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for k := range r.listed {
		if strings.HasPrefix(k, prefix) {
			if out = append(out, k); len(out) >= maxRead {
				break
			}
		}
	}
	return out
}
