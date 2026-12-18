package agenttoken

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Names, short IDs and last-used times of keys (docs/design/ui, "Access
// keys"; #274).
const (
	// DefaultName is a key's name when none is given.
	DefaultName = "Access key"
	// MaxNameLen is the longest name, in characters.
	MaxNameLen = 60
	// ShownLen is how many characters of a key's nonce Issued.Shown keeps.
	ShownLen = 6
	// UsedEvery is how often, at most, a key's last-used time is saved, so
	// a busy agent doesn't write on every call.
	UsedEvery = time.Minute
)

// ErrName is CleanName's refusal.
var ErrName = errors.New("give the access key a name of 1 to 60 characters on one line, for example laptop-1")

// CleanName is name as a key keeps it: trimmed, DefaultName when empty. It
// refuses a name longer than MaxNameLen characters, or with control
// characters (line breaks, tabs) or the invisible marks that turn text
// around (ErrName).
func CleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return DefaultName, nil
	case !utf8.ValidString(name) || utf8.RuneCountInString(name) > MaxNameLen:
		return "", ErrName
	}
	for _, c := range name {
		if unicode.IsControl(c) || unicode.Is(unicode.Bidi_Control, c) {
			return "", ErrName
		}
	}
	return name, nil
}

// fillShown gives t its short ID when it has none: keys made before short
// IDs existed were saved without one.
func fillShown(t *Issued) {
	if t.Shown == "" {
		t.Shown = shownID(t.Nonce)
	}
}

// shownID is Issued.Shown for nonce.
func shownID(nonce string) string {
	if len(nonce) > ShownLen {
		return nonce[:ShownLen]
	}
	return nonce
}

// UsedBackend is a Backend that also keeps when a key was last used
// (store.Keys). With a Backend without it, the last-used time is kept in
// memory only.
type UsedBackend interface {
	// Used sets the key's last-used time to at, unless it is at most
	// UsedEvery before at already.
	Used(ctx context.Context, nonce string, at time.Time) error
}

// RepoBackend is a Backend that cancels every working access key of one
// repository in one write (store.Keys). With a Backend without it,
// CancelRepo cancels them one at a time.
type RepoBackend interface {
	// CancelRepo cancels the access keys (Kind "") of repo, in any case,
	// that work at at, and returns their nonces.
	CancelRepo(ctx context.Context, repo, by string, byID int64, at time.Time) ([]string, error)
}

// used records that the key with nonce was just checked successfully, at
// most once per UsedEvery: with a Backend, the time memory holds is the
// one just read from it, so the limit holds across server copies. A
// failed write is left alone: the time is for display, and the next check
// after UsedEvery tries again.
func (r *Registry) used(ctx context.Context, nonce string, now time.Time) {
	if r == nil || nonce == "" {
		return
	}
	now = now.UTC()
	r.mu.Lock()
	t, ok := r.byNonce[nonce]
	if !ok || r.waiting || (!t.LastUsed.IsZero() && now.Sub(t.LastUsed) < UsedEvery) {
		r.mu.Unlock()
		return
	}
	t.LastUsed = now
	if be := r.be; be != nil {
		r.version++
		r.mu.Unlock()
		if u, ok := be.(UsedBackend); ok {
			ctx, cancel := context.WithTimeout(ctx, backendTimeout)
			u.Used(ctx, nonce, now) //nolint:errcheck // for display: see above
			cancel()
		}
		return
	}
	r.changedLocked(nonce)
	changed := r.Changed
	r.mu.Unlock()
	if changed != nil {
		changed()
	}
}

// CancelRepo stops every working access key of repo (any case) at once,
// for good, as when one leaked: the keys made on the Agents page, owned
// ones included. Other repositories' keys, computers' keys and the keys of
// runs going on keep working. by says who cancelled them, for display. It
// reports how many it cancelled (keys cancelled already don't count).
func (r *Registry) CancelRepo(repo, by string, now time.Time) (int, error) {
	return r.CancelRepoBy(repo, by, 0, now)
}

// CancelRepoBy is CancelRepo by a person: by is their login (for display)
// and byID their account ID (0 without sign-in). Before saved keys are
// read it cancels nothing and answers ErrNotRead (try again). With a
// Backend, the cancels are written there, so every server copy refuses the
// keys at their next check; when it can't be written, the keys held here
// are cancelled here and saved later, and the answer is ErrUnavailable:
// the other copies may still take them until then.
func (r *Registry) CancelRepoBy(repo, by string, byID int64, now time.Time) (int, error) {
	if r == nil || repo == "" {
		return 0, nil
	}
	at := now.UTC()
	r.mu.Lock()
	if r.waiting {
		r.mu.Unlock()
		return 0, ErrNotRead
	}
	be := r.be
	if be == nil {
		n := r.cancelRepoLocked(repo, by, byID, at, nil)
		changed := r.Changed
		r.mu.Unlock()
		if n > 0 && changed != nil {
			changed()
		}
		return n, nil
	}
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), backendTimeout)
	nonces, err := r.cancelRepoIn(ctx, be, repo, by, byID, at)
	cancel()
	r.mu.Lock()
	for _, nonce := range nonces {
		if t := r.byNonce[nonce]; t != nil && t.Cancelled.IsZero() {
			t.Cancelled, t.CancelledBy, t.CancelledByID = at, by, byID
			r.version++
		}
	}
	// Keys memory holds that the Backend didn't cancel: only the ones not
	// saved yet count (the rest were cancelled elsewhere already), but all
	// are cancelled here, the stricter.
	n := len(nonces) + r.cancelRepoLocked(repo, by, byID, at, r.dirty)
	changed := r.Changed
	r.mu.Unlock()
	if changed != nil {
		changed()
	}
	if err != nil {
		return n, unavailable(err)
	}
	return n, nil
}

// cancelRepoIn cancels repo's working access keys in be and returns their
// nonces: in one write when be can (RepoBackend), else one at a time,
// the keys memory holds after reading the latest from be.
func (r *Registry) cancelRepoIn(ctx context.Context, be Backend, repo, by string, byID int64, at time.Time) ([]string, error) {
	if rb, ok := be.(RepoBackend); ok {
		return rb.CancelRepo(ctx, repo, by, byID, at)
	}
	if err := r.Refresh(ctx, at); err != nil {
		return nil, err
	}
	r.mu.Lock()
	var todo []string
	for _, nonce := range r.byRepo[strings.ToLower(repo)] {
		if t := r.byNonce[nonce]; t != nil && repoAccessKey(t, repo) && t.Live(at) {
			todo = append(todo, nonce)
		}
	}
	r.mu.Unlock()
	var out []string
	for _, nonce := range todo {
		got, found, err := be.Cancel(ctx, nonce, by, byID, at)
		if err != nil {
			return out, err
		}
		if found && got.Cancelled.Equal(at) && got.CancelledBy == by {
			out = append(out, nonce)
		}
	}
	return out, nil
}

// cancelRepoLocked cancels the working access keys of repo memory holds
// and reports how many: all of them when count is nil, else only those in
// count (the others are cancelled too, without counting). It looks only
// at repo's own list (byRepo), so the work is bounded by that
// repository's keys, not every key held.
func (r *Registry) cancelRepoLocked(repo, by string, byID int64, at time.Time, count map[string]uint64) int {
	n := 0
	for _, nonce := range r.byRepo[strings.ToLower(repo)] {
		t := r.byNonce[nonce]
		if t == nil || !repoAccessKey(t, repo) || !t.Live(at) {
			continue
		}
		_, unsaved := count[nonce]
		t.Cancelled, t.CancelledBy, t.CancelledByID = at, by, byID
		if count == nil || unsaved {
			n++
		}
		r.changedLocked(nonce)
	}
	return n
}

// RepoName is repo (any case) as its access keys keep it: the name the
// newest one held was made for, which is the repository's own name, not
// the case someone typed. "" when no access key of repo is held.
func (r *Registry) RepoName(repo string) string {
	if r == nil || repo == "" {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var newest *Issued
	for _, nonce := range r.byRepo[strings.ToLower(repo)] {
		t := r.byNonce[nonce]
		if t == nil || !repoAccessKey(t, repo) {
			continue
		}
		if newest == nil || t.Issued.After(newest.Issued) {
			newest = t
		}
	}
	if newest == nil {
		return ""
	}
	return newest.Repo
}

// repoAccessKey reports whether t is an access key (not a computer's or a
// run's key) of repo, in any case.
func repoAccessKey(t *Issued, repo string) bool {
	return t.Kind == "" && strings.EqualFold(t.Repo, repo)
}
