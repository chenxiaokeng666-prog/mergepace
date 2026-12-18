package azuredevops

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/mergepace/mergepace/internal/codehost"
)

var _ codehost.HeadMover = (*Adapter)(nil)

// fullSHA is a commit named in full: the only name a head move is read for.
var fullSHA = regexp.MustCompile(`^([0-9a-fA-F]{40}|[0-9a-fA-F]{64})$`)

// moveBranch is a branch as the head move reads it: no "..", so it can't
// name anything but a branch.
var moveBranch = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/-]{0,254}$`)

// ReadHeadMove reads how a pull request's head moved from approved to head
// (approval carry-over): each commit's parents from head back along first
// parents while they are merge commits, then, only when that walk reaches
// approved, whether the base branch contains each merged-in parent (the
// commit it has in common with the branch is the parent itself) and both
// heads' own changes (each one's diff from the commit it has in common with
// the branch). It stops reading as soon as the answer can't be a carry;
// what it didn't read is left out. Azure DevOps gives no patch text, so a
// file's change is identified by its path, how it changed and the ID of the
// file's content after it; a list Azure DevOps cut short, a folder-only
// answer or a file without a content ID is left unread, never complete.
// Commits not named by a full SHA send nothing.
func (a *Adapter) ReadHeadMove(ctx context.Context, repoID, approved, head, base string) (codehost.HeadMove, error) {
	m := codehost.HeadMove{Approved: approved, Head: head, Base: base}
	root, err := a.repoURL(repoID)
	if err != nil {
		return m, err
	}
	if !fullSHA.MatchString(approved) || !fullSHA.MatchString(head) || !moveBranch.MatchString(base) || strings.Contains(base, "..") {
		return m, nil
	}
	for sha := head; len(m.Links) < codehost.MaxMoveLinks; {
		parents, err := a.parents(ctx, root, sha)
		if err != nil {
			return m, err
		}
		m.Links = append(m.Links, codehost.CommitLink{SHA: sha, Parents: parents})
		if len(parents) < 2 {
			return m, nil
		}
		if strings.EqualFold(parents[0], approved) {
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
			d, err := a.diffTo(ctx, root, p, base, 1, 0)
			if err != nil {
				return m, err
			}
			on := strings.EqualFold(d.CommonCommit, p)
			m.OnBase[p] = on
			if !on {
				return m, nil
			}
		}
	}
	ad, err := a.ownDiff(ctx, root, approved, base)
	if err != nil {
		return m, err
	}
	m.ApprovedDiff = ad
	if !ad.Complete {
		return m, nil // the answer can't be a carry: don't read the head's
	}
	m.HeadDiff, err = a.ownDiff(ctx, root, head, base)
	return m, err
}

// parents reads a commit's parents, first parent first. An answer for
// another commit, or a parent that isn't a full SHA, is unusable.
func (a *Adapter) parents(ctx context.Context, root, sha string) ([]string, error) {
	var c struct {
		CommitID string   `json:"commitId"`
		Parents  []string `json:"parents"`
	}
	if err := a.get(ctx, root+"/commits/"+strings.ToLower(sha), nil, &c); err != nil {
		return nil, fail(err)
	}
	if !strings.EqualFold(c.CommitID, sha) {
		return nil, errAnswer
	}
	for _, p := range c.Parents {
		if !fullSHA.MatchString(p) {
			return nil, errAnswer
		}
	}
	return c.Parents, nil
}

// commitDiff is Azure DevOps's answer to a diff of a commit with a branch.
type commitDiff struct {
	CommonCommit       string         `json:"commonCommit"`
	AllChangesIncluded bool           `json:"allChangesIncluded"`
	ChangeCounts       map[string]int `json:"changeCounts"`
	Changes            []struct {
		ChangeType   string `json:"changeType"`
		OriginalPath string `json:"originalPath"`
		Item         struct {
			Path     string `json:"path"`
			ObjectID string `json:"objectId"`
			IsFolder bool   `json:"isFolder"`
			Type     string `json:"gitObjectType"`
		} `json:"item"`
	} `json:"changes"`
}

// diffTo reads one page of a commit's changes against the branch: with
// diffCommonCommit, the commit's own changes since the commit it has in
// common with the branch. CommonCommit must come back as a full SHA.
func (a *Adapter) diffTo(ctx context.Context, root, sha, branch string, top, skip int) (commitDiff, error) {
	var d commitDiff
	q := url.Values{
		"baseVersion": {branch}, "baseVersionType": {"branch"},
		"targetVersion": {strings.ToLower(sha)}, "targetVersionType": {"commit"},
		"diffCommonCommit": {"true"},
		"$top":             {strconv.Itoa(top)}, "$skip": {strconv.Itoa(skip)},
	}
	if err := a.get(ctx, root+"/diffs/commits", q, &d); err != nil {
		return d, fail(err)
	}
	if !fullSHA.MatchString(d.CommonCommit) {
		return d, errAnswer
	}
	return d, nil
}

// ownDiff reads a commit's own changes against the branch, a page at a
// time. Complete only when Azure DevOps says every change is included, the
// pages added up to its own count of changes, and every file has a content
// ID to tell its change by.
func (a *Adapter) ownDiff(ctx context.Context, root, sha, branch string) (codehost.OwnDiff, error) {
	out := codehost.OwnDiff{Files: map[string]string{}}
	complete, seen := true, 0
	for skip := 0; ; skip += pageSize {
		d, err := a.diffTo(ctx, root, sha, branch, pageSize, skip)
		if err != nil {
			return out, err
		}
		if skip == 0 {
			out.MergeBase = d.CommonCommit
		} else if !strings.EqualFold(out.MergeBase, d.CommonCommit) {
			return out, errAnswer // the branch moved between pages
		}
		for _, c := range d.Changes {
			seen++
			if c.Item.IsFolder || strings.EqualFold(c.Item.Type, "tree") {
				continue
			}
			kind := strings.ToLower(c.ChangeType)
			status, patch := "modified", ""
			switch {
			case strings.Contains(kind, "delete"):
				status, patch = "removed", "deleted"
			case strings.Contains(kind, "rename"):
				status = "renamed"
			case strings.Contains(kind, "add"):
				status = "added"
			}
			if status != "removed" && c.Item.ObjectID != "" {
				patch = "content " + c.Item.ObjectID
			}
			path := strings.TrimPrefix(c.Item.Path, "/")
			old := strings.TrimPrefix(c.OriginalPath, "/")
			if path == "" || patch == "" || (status == "renamed" && old == "") {
				complete = false // a change not read in full
			}
			if status != "renamed" || old == path {
				old = ""
			}
			id := ""
			if path != "" && patch != "" {
				id = codehost.PatchID(status, old, patch)
			}
			for _, n := range []string{path, old} {
				if n != "" {
					out.Files[n] = id
				}
			}
		}
		if d.AllChangesIncluded {
			// Azure DevOps counts every change by kind: all must be here.
			total := 0
			for _, n := range d.ChangeCounts {
				total += n
			}
			if len(d.ChangeCounts) > 0 && total != seen {
				complete = false
			}
			break
		}
		if len(d.Changes) == 0 || skip+pageSize >= maxFiles {
			complete = false // cut short: never complete
			break
		}
	}
	out.Complete = complete && len(out.Files) > 0
	return out, nil
}
