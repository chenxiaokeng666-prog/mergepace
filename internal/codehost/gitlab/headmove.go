package gitlab

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/mergepace/mergepace/internal/codehost"
)

var _ codehost.HeadMover = (*Adapter)(nil)

// compareFilesMax is the most changed files a compare answer is trusted
// to list: GitLab cuts a compare's diffs off near its own limit without
// saying so, so an answer this long counts as cut short.
const compareFilesMax = 1000

// ReadHeadMove reads how a merge request's head moved from approved to
// head (#5151), as the GitHub adapter does: each commit's parents from head
// back along first parents while they are merge commits, then, only when
// that walk reaches approved, whether the base branch contains each
// merged-in parent (its merge base with the branch is the parent itself)
// and both heads' own changes (a compare from each one's merge base with
// the branch). It stops reading as soon as the answer can't be a carry;
// what it didn't read is left out, and anything it can't read is an error.
// A commit not named by a full SHA sends nothing.
func (a *Adapter) ReadHeadMove(ctx context.Context, repoID, approved, head, base string) (codehost.HeadMove, error) {
	m := codehost.HeadMove{Approved: approved, Head: head, Base: base}
	if !numeric(repoID) {
		return m, codehost.ErrNotFound
	}
	if !fullSHA(approved) || !fullSHA(head) || base == "" {
		return m, nil
	}
	for sha := head; len(m.Links) < codehost.MaxMoveLinks; {
		parents, err := a.commitParents(ctx, repoID, sha)
		if err != nil {
			return m, err
		}
		m.Links = append(m.Links, codehost.CommitLink{SHA: sha, Parents: parents})
		if len(parents) < 2 {
			return m, nil
		}
		if parents[0] == approved {
			m.LinksComplete = true
			break
		}
		sha = parents[0]
	}
	if !m.LinksComplete {
		return m, nil
	}
	m.OnBase = map[string]bool{}
	for _, l := range m.Links {
		for _, p := range l.Parents[1:] {
			if _, done := m.OnBase[p]; done {
				continue
			}
			mb, err := a.mergeBase(ctx, repoID, p, base)
			if err != nil {
				return m, err
			}
			m.OnBase[p] = mb == p
			if mb != p {
				return m, nil
			}
		}
	}
	for _, d := range []struct {
		sha string
		out *codehost.OwnDiff
	}{{approved, &m.ApprovedDiff}, {head, &m.HeadDiff}} {
		own, err := a.ownDiff(ctx, repoID, d.sha, base)
		if err != nil {
			return m, err
		}
		*d.out = own
	}
	return m, nil
}

var errCommit = errors.New("GitLab answered about a commit with something Mergepace can't use: try again later")

// commitParents reads a commit's parents, the first parent first. A commit
// answered without its own SHA, or with a parent that isn't a full SHA, is
// an error, never a guess.
func (a *Adapter) commitParents(ctx context.Context, repoID, sha string) ([]string, error) {
	p, _ := projectPath(repoID, "/repository/commits/"+sha)
	var b struct {
		ID        string   `json:"id"`
		ParentIDs []string `json:"parent_ids"`
	}
	if err := a.get(ctx, p, &b); err != nil {
		return nil, fail(err)
	}
	if b.ID != sha {
		return nil, errCommit
	}
	for _, id := range b.ParentIDs {
		if !fullSHA(id) {
			return nil, errCommit
		}
	}
	return append([]string{}, b.ParentIDs...), nil
}

// mergeBase reads the merge base of a commit and the base branch.
func (a *Adapter) mergeBase(ctx context.Context, repoID, sha, base string) (string, error) {
	q := url.Values{"refs[]": {sha, base}}
	p, _ := projectPath(repoID, "/repository/merge_base?"+q.Encode())
	var b struct {
		ID string `json:"id"`
	}
	if err := a.get(ctx, p, &b); err != nil {
		return "", fail(err)
	}
	if !fullSHA(b.ID) {
		return "", errCommit
	}
	return b.ID, nil
}

// ownDiff reads a commit's own changes: its merge base with the base
// branch, then a compare from there. A diff GitLab cut short (collapsed,
// too large, empty for a file that changed, or the compare's own limit)
// leaves the file's patch "" (unread), or Complete false for the compare.
func (a *Adapter) ownDiff(ctx context.Context, repoID, sha, base string) (codehost.OwnDiff, error) {
	mb, err := a.mergeBase(ctx, repoID, sha, base)
	if err != nil {
		return codehost.OwnDiff{}, err
	}
	q := url.Values{"from": {mb}, "to": {sha}, "straight": {"true"}}
	p, _ := projectPath(repoID, "/repository/compare?"+q.Encode())
	var b struct {
		CompareTimeout bool `json:"compare_timeout"`
		Diffs          []struct {
			OldPath     string `json:"old_path"`
			NewPath     string `json:"new_path"`
			NewFile     bool   `json:"new_file"`
			RenamedFile bool   `json:"renamed_file"`
			DeletedFile bool   `json:"deleted_file"`
			Diff        string `json:"diff"`
			Collapsed   bool   `json:"collapsed"`
			TooLarge    bool   `json:"too_large"`
		} `json:"diffs"`
	}
	if err := a.get(ctx, p, &b); err != nil {
		return codehost.OwnDiff{}, fail(err)
	}
	out := codehost.OwnDiff{
		MergeBase: mb, Files: make(map[string]string, len(b.Diffs)),
		Complete: !b.CompareTimeout && len(b.Diffs) < compareFilesMax,
	}
	for _, d := range b.Diffs {
		status, prev := "modified", ""
		switch {
		case d.NewFile:
			status = "added"
		case d.DeletedFile:
			status = "removed"
		case d.RenamedFile:
			status = "renamed"
			if d.OldPath != d.NewPath {
				prev = d.OldPath
			}
		}
		id := ""
		// An empty diff is only a whole change for a pure rename; for any
		// other file it is a binary, a mode change or a diff left out.
		if !d.Collapsed && !d.TooLarge && (d.Diff != "" || d.RenamedFile) {
			id = codehost.PatchID(status, prev, d.Diff)
		}
		name := d.NewPath
		if d.DeletedFile {
			name = d.OldPath
		}
		out.Files[name] = id
		if prev != "" && strings.TrimSpace(prev) != "" {
			out.Files[prev] = id
		}
	}
	return out, nil
}
