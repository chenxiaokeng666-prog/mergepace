package pathsuggest

import (
	"cmp"
	"slices"
)

const (
	// MaxMerges is how many merges a co-change answer reads (the newest).
	MaxMerges = 200
	// MaxMergeFiles is how many changed files of one merge are read (the
	// code host's own cap on a pull request's file list).
	MaxMergeFiles = 3000
	// MinChanges is the fewest merges a file must have changed in before
	// its history says anything.
	MinChanges = 5
	// MinSharePercent is the share of those merges, in percent, in which
	// another file must have changed too.
	MinSharePercent = 60
	// SourceHistory labels a path that came from merge history.
	SourceHistory = "history"
)

// Merge is one merged pull request: its number and the files it changed.
// The caller saves and loads these; nothing here reads them from anywhere.
type Merge struct {
	Number int
	Files  []string
}

// CoChange is a file that changed together with the asked-for file.
type CoChange struct {
	Path string
	// Merges is in how many of the file's merges Path changed too.
	Merges int
	// Share is Merges as a percentage of the file's merges.
	Share int
	// Source says where the path came from (SourceHistory), so the
	// suggester can label it.
	Source string
}

// CoChanged returns the files that changed together with file in at least
// MinSharePercent percent of the merges that changed it, when file changed
// in at least MinChanges of them. merges are newest first: only the first
// MaxMerges distinct ones are read (a number seen twice counts once, at its
// first place) and at most MaxMergeFiles files of each. tree is the files
// the repository has now: a file not in it (renamed or deleted) is dropped,
// and so is an answer for a file not in it. At most MaxPaths are returned,
// highest share first, ties by path. With nothing found it returns nil.
func CoChanged(file string, merges []Merge, tree []string) []CoChange {
	file = clean(file)
	exists := make(map[string]bool, len(tree))
	for _, f := range tree {
		exists[clean(f)] = true
	}
	if !exists[file] {
		return nil
	}

	seen := map[int]bool{}
	total := 0
	together := map[string]int{}
	read := 0
	for _, m := range merges {
		if read == MaxMerges {
			break
		}
		if seen[m.Number] {
			continue
		}
		seen[m.Number] = true
		read++
		files := m.Files
		if len(files) > MaxMergeFiles {
			files = files[:MaxMergeFiles]
		}
		set := make(map[string]bool, len(files))
		for _, f := range files {
			set[clean(f)] = true
		}
		if !set[file] {
			continue
		}
		total++
		for f := range set {
			if f != file && exists[f] {
				together[f]++
			}
		}
	}
	if total < MinChanges {
		return nil
	}

	var out []CoChange
	for f, n := range together {
		if n*100 < MinSharePercent*total {
			continue
		}
		out = append(out, CoChange{Path: f, Merges: n, Share: n * 100 / total, Source: SourceHistory})
	}
	slices.SortFunc(out, func(a, b CoChange) int {
		// Compare exact shares (Merges is over the same total), not the
		// rounded percentage.
		return cmp.Or(cmp.Compare(b.Merges, a.Merges), cmp.Compare(a.Path, b.Path))
	})
	if len(out) > MaxPaths {
		out = out[:MaxPaths]
	}
	return out
}
