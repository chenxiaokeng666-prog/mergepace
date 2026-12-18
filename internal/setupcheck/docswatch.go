package setupcheck

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/listcache"
	"github.com/mergepace/mergepace/internal/match"
)

// KeyDocsWatch is the optional row that suggests which folders' changes
// need docs (docs.watch; launch design, "A ready-made team", part 2).
const KeyDocsWatch = "docs_watch"

// Limits of the suggestion: it reads at most MaxDocsMerges merges of the
// last DocsDays days, suggests at most MaxDocsSuggest folders, and only
// those with at least MinDocsMerges merges behind them, at least half of
// which came with docs changes.
const (
	DocsDays       = 90
	MaxDocsMerges  = 100
	MaxDocsSuggest = 3
	MinDocsMerges  = 3
	// docsEvery is how often a repository's merges are read again; the rows
	// are rebuilt every 15 minutes from this cached answer.
	docsEvery   = 24 * time.Hour
	maxDocsKept = 5000 // repositories with a kept answer
)

// Merge is one merged pull request: the files it changed.
type Merge struct {
	Files []string
}

// MergeReader reads merged pull requests from a code host (an adapter
// implements it, like Host). It returns at most max merges merged at or
// after since, newest first, each with the files it changed.
type MergeReader interface {
	RecentMerges(ctx context.Context, repo string, since time.Time, max int) ([]Merge, error)
}

// DocsSettings tells the runner a repository's docs settings (the ones in
// force: docs.paths and docs.watch). Optional on Runner.Settings.
type DocsSettings interface {
	Docs(repo string) (paths, watch []string)
}

// topFolder is the first-level folder of a path: "" for a file in the
// root and for dot-folders (.github and the like), which docs don't
// follow.
func topFolder(p string) string {
	dir, _, ok := strings.Cut(p, "/")
	if !ok || dir == "" || strings.HasPrefix(dir, ".") {
		return ""
	}
	return dir
}

// SuggestWatch gives the top folders whose changes most often came with
// docs changes: for each folder, the merges that changed it, and how many
// of those also changed a docs file (a file matching docsPaths). It keeps
// folders with at least MinDocsMerges merges and at least half with docs,
// best share first (then more merges, then name), at most MaxDocsSuggest.
// Merges that changed only docs, or no folder, count for nothing.
func SuggestWatch(merges []Merge, docsPaths []string) []string {
	type tally struct{ all, withDocs int }
	by := map[string]*tally{}
	for _, m := range merges {
		docs := false
		folders := map[string]bool{}
		for _, f := range m.Files {
			if match.Any(docsPaths, f) {
				docs = true
				continue
			}
			if d := topFolder(f); d != "" {
				folders[d] = true
			}
		}
		for d := range folders {
			t := by[d]
			if t == nil {
				t = &tally{}
				by[d] = t
			}
			t.all++
			if docs {
				t.withDocs++
			}
		}
	}
	var out []string
	for d, t := range by {
		if t.all >= MinDocsMerges && t.withDocs*2 >= t.all {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := by[out[i]], by[out[j]]
		// a.withDocs/a.all > b.withDocs/b.all, without division
		if x, y := a.withDocs*b.all, b.withDocs*a.all; x != y {
			return x > y
		}
		if a.all != b.all {
			return a.all > b.all
		}
		return out[i] < out[j]
	})
	if len(out) > MaxDocsSuggest {
		out = out[:MaxDocsSuggest]
	}
	return out
}

// docsWatch is the Setup row for the suggestion: only when docs.watch isn't
// set and a suggestion exists (otherwise no row, so people see nothing
// they can't use).
func docsWatch(f Facts, v []string) (Row, bool) {
	if f.DocsWatchSet || len(f.DocsSuggest) == 0 {
		return Row{}, false
	}
	return Row{Key: KeyDocsWatch, State: Optional, Title: say("docs_watch.title", v...),
		Detail: say("docs_watch.detail", with(v, "{folders}", strings.Join(f.DocsSuggest, ", "))...)}, true
}

type docsRead struct {
	at      time.Time
	folders []string
}

// docsCache is the kept answers: at most maxDocsKept repositories, and
// when full the least recently used of the fullest organization goes
// first, so one organization's repositories never push out another's.
func (r *Runner) docsCache() *listcache.LRU[string, docsRead] {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.docs == nil {
		r.docs = listcache.NewLRU[string, docsRead](maxDocsKept, maxDocsKept, func(repo string) string {
			owner, _, _ := strings.Cut(repo, "/")
			return strings.ToLower(owner)
		})
	}
	return r.docs
}

// suggestDocs fills f's docs suggestion for repo when the runner can read
// merges and docs.watch isn't set. The answer is kept for docsEvery
// (a failed read is tried again at the next check), so a repository's merges
// are read once a day, not every 15 minutes. Called with the repository's
// check lock held.
func (r *Runner) suggestDocs(ctx context.Context, repo string, f *Facts) {
	reader, ok := r.Host.(MergeReader)
	if !ok {
		return
	}
	ds, ok := r.Settings.(DocsSettings)
	if !ok {
		return
	}
	paths, watch := ds.Docs(repo)
	if len(watch) > 0 {
		f.DocsWatchSet = true
		return
	}
	key := strings.ToLower(repo)
	cache := r.docsCache()
	got, kept := cache.Get(key)
	if kept && f.Now.Sub(got.at) < docsEvery {
		f.DocsSuggest = got.folders
		return
	}
	merges, err := reader.RecentMerges(ctx, repo, f.Now.AddDate(0, 0, -DocsDays), MaxDocsMerges)
	if err != nil {
		return
	}
	got = docsRead{at: f.Now, folders: SuggestWatch(merges, paths)}
	cache.Put(key, got)
	f.DocsSuggest = got.folders
}
