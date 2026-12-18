package github

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// pullCommitsMax is how many commits GitHub lists for a pull request at
// most (pulls/{n}/commits): a full list may be missing some.
const pullCommitsMax = 250

// ErrTooManyCommits means a pull request has at least pullCommitsMax
// commits, so GitHub's list may be missing some and who made them can't
// all be told.
var ErrTooManyCommits = errors.New("the pull request has too many commits to list them all")

// PullCommitPeople returns the author and committer of every commit in a
// pull request, each with their account ID so they can be matched even
// after a rename (#2287): logins lowercased, each account once, sorted by
// login then ID. A commit whose author or committer GitHub can't match to
// an account adds nobody for that side. A list of pullCommitsMax commits
// returns ErrTooManyCommits with the people of the commits listed (some may
// be missing), and a read that fails returns its error: callers fail
// closed.
func (c *Client) PullCommitPeople(ctx context.Context, owner, name string, number int) ([]CommitPerson, error) {
	type account struct {
		Login string `json:"login"`
		ID    int64  `json:"id"`
	}
	seen := map[CommitPerson]bool{}
	listed := 0
	for page := 1; listed < pullCommitsMax; page++ {
		var batch []struct {
			Author    *account `json:"author"`
			Committer *account `json:"committer"`
		}
		path := fmt.Sprintf("%s/pulls/%d/commits?per_page=100&page=%d", repoPath(owner, name), number, page)
		if err := c.get(ctx, path, &batch); err != nil {
			return nil, err
		}
		listed += len(batch)
		for _, b := range batch {
			for _, a := range []*account{b.Author, b.Committer} {
				if a == nil || (a.Login == "" && a.ID <= 0) {
					continue
				}
				p := CommitPerson{Login: strings.ToLower(a.Login)}
				if a.ID > 0 {
					p.ID = a.ID
				}
				seen[p] = true
			}
		}
		if len(batch) < 100 {
			break
		}
	}
	out := make([]CommitPerson, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Login != out[j].Login {
			return out[i].Login < out[j].Login
		}
		return out[i].ID < out[j].ID
	})
	if listed >= pullCommitsMax {
		return out, ErrTooManyCommits
	}
	return out, nil
}
