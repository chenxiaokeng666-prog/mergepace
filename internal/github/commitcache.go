package github

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The answers kept for one commit (#3315): what a pull request changes
// between a head and a base commit (PullChangesAt) and who wrote and
// committed a commit (CommitAccounts). The merge check reads both for
// every decision, and every re-check of the same head (a review, a
// comment, a label, a CI run finishing) asked GitHub again.
//
// Only a successful, complete answer for full commit SHAs is kept: an
// error (a rate-limited answer included), a file list GitHub may have cut
// short, a tree that couldn't be read or was cut short, or a ref that
// isn't a commit SHA (a branch name moves) is never kept, so the next
// call reads again (fail closed).
//
// An answer is used for commitKeptTTL at most: the commit can't change,
// but what GitHub matches to it can (an email added to an account, an
// account renamed, a file list still being worked out just after a
// push), so a stale answer never stands for long.
//
// Keys name the host, the repository (as its paths do, lowercased: GitHub
// names aren't case-sensitive), the pull request and the SHAs, so another
// repository, or one renamed or moved, never gets these answers.
//
// With a CommitFacts store (KeepCommitFacts; the server's database), each
// answer kept is saved there too, and a memory miss reads it back before
// asking GitHub (#3509), so a restart, a deploy or another server copy
// doesn't ask again. What GitHub can change stands no longer than in
// memory: a commit's accounts (account matching), and a pull request's
// file list and changes (GitHub lists the files of the pull request's
// head when asked, which may not yet be the head they are kept under just
// after a push), are used for commitKeptTTL after GitHub gave them,
// wherever they were read from. Whether a commit has a .gitmodules is read
// at that commit, so a saved answer stands until it goes unused
// (CommitFactUnused).
const (
	commitKeptTTL = 10 * time.Minute
	// commitKeptMax is the most answers kept; the oldest go first.
	commitKeptMax = 5000
	// commitKeptBytes bounds the paths kept, about their size in bytes
	// (each path counts its length plus commitPathCost); the oldest
	// answers go first.
	commitKeptBytes = 32 << 20
	commitPathCost  = 32
)

// Bounds of the saved answers (CommitFacts), for the store to keep.
const (
	// CommitFactsMax and CommitFactsBytes are the most rows and bytes of
	// answers saved; the least recently used go first.
	CommitFactsMax   = 100000
	CommitFactsBytes = 256 << 20
	// CommitFactUnused is how long a saved answer nobody reads is kept.
	CommitFactUnused = 14 * 24 * time.Hour
	// commitPruneEvery is how often a Client asks the store to apply
	// those bounds, on a save.
	commitPruneEvery = 10 * time.Minute
	// commitFactWait bounds each read or save of the store: past it the
	// answer is read from GitHub (a read) or kept in memory only (a save).
	commitFactWait = 2 * time.Second
)

// CommitFact is one answer about a commit as saved (#3509): API is the
// GitHub API address, Repo the repository as owner/name in lower case,
// Kind the kind of answer, Key the commits (and pull request) it is about,
// Body the answer, Saved when GitHub gave it.
type CommitFact struct {
	API, Repo, Kind, Key string
	Body                 []byte
	Saved                time.Time
}

// CommitFacts saves a Client's answers about commits beyond its memory,
// shared by every server copy (the server's database). Every call may
// fail: a read that fails reads GitHub, a save that fails keeps the answer
// in memory only.
type CommitFacts interface {
	// CommitFact returns the answer saved for api, repo, kind and key and
	// notes now as its use; ok is false when there is none.
	CommitFact(ctx context.Context, api, repo, kind, key string, now time.Time) (CommitFact, bool, error)
	// SaveCommitFact saves f, unless an answer saved later is there.
	SaveCommitFact(ctx context.Context, f CommitFact, now time.Time) error
	// PruneCommitFacts deletes the answers unused for CommitFactUnused
	// and those past CommitFactsMax or CommitFactsBytes, least recently
	// used first.
	PruneCommitFacts(ctx context.Context, now time.Time) error
}

// KeepCommitFacts saves c's answers about commits in s too, and reads them
// back from s when its memory has none (#3509).
func (c *Client) KeepCommitFacts(s CommitFacts) {
	k := &c.kept().commits
	k.mu.Lock()
	defer k.mu.Unlock()
	k.store = s
}

// commitCache is the kept answers; its zero value is ready.
type commitCache struct {
	mu     sync.Mutex
	m      map[string]commitAnswer
	order  []string // keys, oldest first
	bytes  int
	store  CommitFacts // nil: memory only
	pruned time.Time   // when the store was last asked to apply its bounds
}

type commitAnswer struct {
	changes           *PullChanges
	modules           bool            // a commit's tree has a .gitmodules (hasModules)
	entries           []pullFileEntry // a pull request's file list at a head (keptEntries)
	author, committer CommitPerson
	at                time.Time
	size              int
}

// fullSHA reports whether s is a full commit SHA as GitHub writes one
// (40 or 64 lowercase hex characters).
func fullSHA(s string) bool {
	return (len(s) == 40 || len(s) == 64) && isHex(s)
}

func (c *Client) commitRepoKey(owner, name string) string {
	return c.BaseURL + "\x00" + strings.ToLower(repoPath(owner, name))
}

func (c *Client) changesKey(owner, name string, number int, head, base string) string {
	return "changes\x00" + c.commitRepoKey(owner, name) + "\x00" + strconv.Itoa(number) + "\x00" + head + "\x00" + base
}

func (c *Client) entriesKey(owner, name string, number int, head string) string {
	return "entries\x00" + c.commitRepoKey(owner, name) + "\x00" + strconv.Itoa(number) + "\x00" + head
}

func (c *Client) modulesKey(owner, name, sha string) string {
	return "modules\x00" + c.commitRepoKey(owner, name) + "\x00" + sha
}

func (c *Client) accountsKey(owner, name, sha string) string {
	return "accounts\x00" + c.commitRepoKey(owner, name) + "\x00" + sha
}

// get gives key's answer while it is fresh: from memory, or else from the
// store, when there is one.
func (k *commitCache) get(key string, now time.Time) (commitAnswer, bool) {
	k.mu.Lock()
	a, ok := k.m[key]
	store := k.store
	k.mu.Unlock()
	if ok && now.Sub(a.at) < commitKeptTTL && !now.Before(a.at) {
		return a, true
	}
	if store == nil {
		return commitAnswer{}, false
	}
	a, at, ok := loadCommitFact(store, key, now)
	if !ok {
		return commitAnswer{}, false
	}
	k.keep(key, a, at)
	return a, true
}

// put keeps a as key's answer, and saves it in the store, when there is
// one.
func (k *commitCache) put(key string, a commitAnswer, now time.Time) {
	if !k.keep(key, a, now) {
		return
	}
	k.mu.Lock()
	store := k.store
	prune := store != nil && (k.pruned.IsZero() || now.Sub(k.pruned) >= commitPruneEvery || now.Before(k.pruned))
	if prune {
		k.pruned = now
	}
	k.mu.Unlock()
	if store == nil {
		return
	}
	f, ok := commitFactOf(key, a)
	if !ok {
		return
	}
	f.Saved = now
	ctx, cancel := context.WithTimeout(context.Background(), commitFactWait)
	defer cancel()
	if store.SaveCommitFact(ctx, f, now) != nil || !prune {
		return
	}
	_ = store.PruneCommitFacts(ctx, now)
}

// keep keeps a as key's answer in memory, given at at, dropping the oldest
// answers past commitKeptMax or commitKeptBytes. False when a alone is
// past commitKeptBytes and isn't kept.
func (k *commitCache) keep(key string, a commitAnswer, at time.Time) bool {
	a.at = at
	a.size = len(key) + commitPathCost
	if a.changes != nil {
		for _, list := range [][]string{a.changes.Files, a.changes.Submodules} {
			for _, p := range list {
				a.size += len(p) + commitPathCost
			}
		}
	}
	for _, e := range a.entries {
		a.size += len(e.name) + len(e.old) + commitPathCost
	}
	if a.size > commitKeptBytes {
		return false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string]commitAnswer{}
	}
	if old, ok := k.m[key]; ok {
		k.bytes -= old.size
		k.order = slices.DeleteFunc(k.order, func(s string) bool { return s == key })
	}
	for len(k.order) > 0 && (len(k.order) >= commitKeptMax || k.bytes+a.size > commitKeptBytes) {
		oldest := k.order[0]
		k.order = k.order[1:]
		k.bytes -= k.m[oldest].size
		delete(k.m, oldest)
	}
	k.m[key] = a
	k.order = append(k.order, key)
	k.bytes += a.size
	return true
}

// The kinds of answer, as keys and saved answers name them.
const (
	factChanges  = "changes"
	factEntries  = "entries"
	factModules  = "modules"
	factAccounts = "accounts"
)

// factExpires reports whether an answer of kind stands only commitKeptTTL
// after GitHub gave it, read from the store too: all but a commit's
// .gitmodules, read at the commit itself.
func factExpires(kind string) bool {
	return kind != factModules
}

// factBody is a saved answer: the one field of its kind is set.
type factBody struct {
	Changes   *PullChanges  `json:"changes,omitempty"`
	Modules   *bool         `json:"modules,omitempty"`
	Entries   *[]factEntry  `json:"entries,omitempty"`
	Author    *CommitPerson `json:"author,omitempty"`
	Committer *CommitPerson `json:"committer,omitempty"`
}

type factEntry struct {
	Name    string `json:"name"`
	Old     string `json:"old,omitempty"`
	Patch   bool   `json:"patch,omitempty"`
	Gitlink bool   `json:"gitlink,omitempty"`
}

// splitCommitKey splits a key (commitRepoKey and the rest, after the kind)
// into the parts a saved answer is keyed by; ok is false for a key not
// built by the key functions above.
func splitCommitKey(key string) (kind, api, repo, rest string, ok bool) {
	parts := strings.SplitN(key, "\x00", 4)
	if len(parts) != 4 || parts[0] == "" || parts[1] == "" || parts[2] == "" || parts[3] == "" {
		return "", "", "", "", false
	}
	// The repository is its path (repoPath), saved as owner/name.
	repo, ok = strings.CutPrefix(parts[2], "/repos/")
	if !ok {
		return "", "", "", "", false
	}
	repo, err := url.PathUnescape(repo)
	if err != nil || strings.Count(repo, "/") != 1 {
		return "", "", "", "", false
	}
	// The rest is a pull request number and SHAs, or a SHA: none holds a
	// "/", so joining with it is unambiguous.
	return parts[0], parts[1], repo, strings.ReplaceAll(parts[3], "\x00", "/"), true
}

// commitFactOf is a's saved form under key (Saved unset); ok is false for
// an answer that isn't saved.
func commitFactOf(key string, a commitAnswer) (CommitFact, bool) {
	kind, api, repo, rest, ok := splitCommitKey(key)
	if !ok {
		return CommitFact{}, false
	}
	var b factBody
	switch kind {
	case factChanges:
		if a.changes == nil {
			return CommitFact{}, false
		}
		ch := clonePullChanges(*a.changes)
		b.Changes = &ch
	case factModules:
		has := a.modules
		b.Modules = &has
	case factEntries:
		list := make([]factEntry, len(a.entries))
		for i, e := range a.entries {
			list[i] = factEntry{Name: e.name, Old: e.old, Patch: e.patch, Gitlink: e.gitlink}
		}
		b.Entries = &list
	case factAccounts:
		author, committer := a.author, a.committer
		b.Author, b.Committer = &author, &committer
	default:
		return CommitFact{}, false
	}
	body, err := json.Marshal(b)
	if err != nil {
		return CommitFact{}, false
	}
	return CommitFact{API: api, Repo: repo, Kind: kind, Key: rest, Body: body}, true
}

// loadCommitFact reads key's answer from store, and when GitHub gave it:
// ok is false when there is none, it can't be read or understood, or it is
// an answer of a kind that expires and is past commitKeptTTL (or from the
// future: another copy's clock), so GitHub is asked (fail closed).
func loadCommitFact(store CommitFacts, key string, now time.Time) (commitAnswer, time.Time, bool) {
	kind, api, repo, rest, ok := splitCommitKey(key)
	if !ok {
		return commitAnswer{}, time.Time{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), commitFactWait)
	defer cancel()
	f, ok, err := store.CommitFact(ctx, api, repo, kind, rest, now)
	if err != nil || !ok || f.Saved.IsZero() {
		return commitAnswer{}, time.Time{}, false
	}
	at := now // memory keeps it commitKeptTTL from now
	if factExpires(kind) {
		if now.Sub(f.Saved) >= commitKeptTTL || now.Before(f.Saved) {
			return commitAnswer{}, time.Time{}, false
		}
		at = f.Saved // no longer than GitHub's answer stands
	}
	var b factBody
	if json.Unmarshal(f.Body, &b) != nil {
		return commitAnswer{}, time.Time{}, false
	}
	var a commitAnswer
	switch {
	case kind == factChanges && b.Changes != nil:
		ch := clonePullChanges(*b.Changes)
		a.changes = &ch
	case kind == factModules && b.Modules != nil:
		a.modules = *b.Modules
	case kind == factEntries && b.Entries != nil:
		a.entries = make([]pullFileEntry, len(*b.Entries))
		for i, e := range *b.Entries {
			if e.Name == "" {
				return commitAnswer{}, time.Time{}, false
			}
			a.entries[i] = pullFileEntry{name: e.Name, old: e.Old, patch: e.Patch, gitlink: e.Gitlink}
		}
	case kind == factAccounts && b.Author != nil && b.Committer != nil:
		a.author, a.committer = *b.Author, *b.Committer
	default:
		return commitAnswer{}, time.Time{}, false
	}
	return a, at, true
}

// len is how many answers are kept.
func (k *commitCache) len() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.m)
}

// clonePullChanges copies ch, so a caller changing its lists can't change
// a kept answer.
func clonePullChanges(ch PullChanges) PullChanges {
	ch.Files = slices.Clone(ch.Files)
	ch.Submodules = slices.Clone(ch.Submodules)
	return ch
}
