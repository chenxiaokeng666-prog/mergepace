package azuredevops

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/mergepace/mergepace/internal/codehost"
)

var _ codehost.PathLister = (*Adapter)(nil)

// ChangedPaths lists the paths a pull request's newest iteration touches
// (a renamed file under both names, each path once, no folders) from the
// first page of that iteration's changes at the largest page size. It is
// two reads: the iterations (for the newest number, as ChangeFiles reads
// it) and that one page; there is no read for more. A pull request with
// more files than one page is listed as far as the page goes: replay
// counts what it is given. What can't be read is an error, never an empty
// list; a pull request with no iteration yet has no paths.
func (a *Adapter) ChangedPaths(ctx context.Context, repoID string, number int) ([]string, error) {
	base, err := a.repoURL(repoID)
	if err != nil {
		return nil, err
	}
	if number <= 0 {
		return nil, codehost.ErrNotFound
	}
	pr := base + "/pullRequests/" + strconv.Itoa(number)
	var its struct {
		Value []struct {
			ID int `json:"id"`
		} `json:"value"`
	}
	if err := a.get(ctx, pr+"/iterations", nil, &its); err != nil {
		return nil, fail(err)
	}
	last := 0
	for _, it := range its.Value {
		last = max(last, it.ID)
	}
	paths := []string{}
	if last == 0 {
		return paths, nil // nothing pushed yet
	}
	var ch struct {
		Entries []struct {
			OriginalPath string `json:"originalPath"`
			Item         struct {
				Path     string `json:"path"`
				IsFolder bool   `json:"isFolder"`
			} `json:"item"`
		} `json:"changeEntries"`
	}
	q := url.Values{"$top": {strconv.Itoa(pageSize)}}
	if err := a.get(ctx, pr+"/iterations/"+strconv.Itoa(last)+"/changes", q, &ch); err != nil {
		return nil, fail(err)
	}
	seen := map[string]bool{}
	for _, e := range ch.Entries {
		if e.Item.IsFolder {
			continue
		}
		for _, p := range []string{e.Item.Path, e.OriginalPath} {
			if p = strings.TrimPrefix(p, "/"); p != "" && !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	return paths, nil
}
