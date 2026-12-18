package pathsuggest

import "slices"

// SourceText labels a path that came from the task's own text.
const SourceText = "text"

// Pick is one suggested path and where it came from: SourceText (the task's
// text, as Suggest returns it) or SourceHistory (files that usually change
// with a text pick, from saved merges).
type Pick struct {
	Path   string
	Source string
}

// WithHistory returns picked (Suggest's answer, in order) as SourceText
// picks, then, for each picked file in turn, the files CoChanged finds for
// it in merges (the repository's saved merges, newest first) as
// SourceHistory picks. A path already picked is never added again, and at
// most MaxPaths are returned: the text's picks first, so history only fills
// what is left. Folders (dir/**) have no history. With no merges the answer
// is exactly picked, all SourceText. It reads nothing and calls nothing.
func WithHistory(picked []string, merges []Merge, tree []string) []Pick {
	out := make([]Pick, 0, len(picked))
	for _, p := range picked {
		out = append(out, Pick{Path: p, Source: SourceText})
	}
	if len(merges) == 0 {
		return out
	}
	have := make(map[string]bool, len(picked))
	for _, p := range picked {
		have[p] = true
	}
	for _, p := range picked {
		for _, c := range CoChanged(p, merges, tree) {
			if len(out) >= MaxPaths {
				return out
			}
			if have[c.Path] {
				continue
			}
			have[c.Path] = true
			out = append(out, Pick{Path: c.Path, Source: c.Source})
		}
	}
	return out
}

// PickPaths is the paths of picks, in order.
func PickPaths(picks []Pick) []string {
	out := make([]string, len(picks))
	for i, p := range picks {
		out[i] = p.Path
	}
	return slices.Clip(out)
}
