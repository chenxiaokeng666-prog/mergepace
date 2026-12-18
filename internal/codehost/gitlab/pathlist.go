package gitlab

import (
	"context"

	"github.com/mergepace/mergepace/internal/codehost"
)

var _ codehost.PathLister = (*Adapter)(nil)

// ChangedPaths lists the paths a merge request touches in one read: the
// first page of its diffs at the largest page size, both names of a
// renamed file, each path once. A change with more files than one page
// is listed as far as that page goes, with no read for more: replay counts
// what it is given. What can't be read is an error, never an empty list.
func (a *Adapter) ChangedPaths(ctx context.Context, repoID string, number int) ([]string, error) {
	p, ok := mrPath(repoID, number, "/diffs"+query("per_page", pageSize))
	if !ok {
		return nil, codehost.ErrNotFound
	}
	var diffs []struct {
		OldPath string `json:"old_path"`
		NewPath string `json:"new_path"`
	}
	if err := a.get(ctx, p, &diffs); err != nil {
		return nil, fail(err)
	}
	seen := map[string]bool{}
	paths := []string{}
	for _, d := range diffs {
		for _, f := range []string{d.NewPath, d.OldPath} {
			if f != "" && !seen[f] {
				seen[f] = true
				paths = append(paths, f)
			}
		}
	}
	return paths, nil
}
