package bitbucket

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/integration"
)

var _ codehost.HeadMover = (*Adapter)(nil)

// fullSHA is a commit named in full: the only name a head move is read for.
var fullSHA = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// branchName is a branch as the head move reads it: no "..", so it can't
// widen a revision range.
var branchName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/-]{0,254}$`)

// ReadHeadMove reads how a pull request's head moved from approved to head
// (#3753, for approval carry-over): each commit's parents from head back
// along first parents while they are merge commits, then, only when that
// walk reaches approved, whether the base branch contains each merged-in
// parent (the merge base of the parent and the branch is the parent) and
// both heads' own changes (the diff from each one's merge base with the
// branch). It stops reading as soon as the answer can't be a carry; what it
// didn't read is left out. A diff Bitbucket cut short, a binary file or a
// path it can't match to a file is left unread, never complete. Commits not
// named by a full SHA send nothing.
func (a *Adapter) ReadHeadMove(ctx context.Context, repoID, approved, head, base string) (codehost.HeadMove, error) {
	m := codehost.HeadMove{Approved: approved, Head: head, Base: base}
	if _, err := a.repoURL(repoID); err != nil {
		return m, err
	}
	if !fullSHA.MatchString(approved) || !fullSHA.MatchString(head) || !branchName.MatchString(base) || strings.Contains(base, "..") {
		return m, nil
	}
	for sha := head; len(m.Links) < codehost.MaxMoveLinks; {
		parents, err := a.parents(ctx, repoID, sha)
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
			mb, err := a.mergeBase(ctx, repoID, p, base)
			if err != nil {
				return m, err
			}
			on := strings.EqualFold(mb, p)
			m.OnBase[p] = on
			if !on {
				return m, nil
			}
		}
	}
	d, err := a.ownDiff(ctx, repoID, approved, base)
	if err != nil {
		return m, err
	}
	m.ApprovedDiff = d
	if !d.Complete {
		return m, nil // the answer can't be a carry: don't read the head's
	}
	m.HeadDiff, err = a.ownDiff(ctx, repoID, head, base)
	return m, err
}

// parents reads a commit's parents, first parent first.
func (a *Adapter) parents(ctx context.Context, repoID, sha string) ([]string, error) {
	u, err := a.repoURL(repoID, "commit", sha)
	if err != nil {
		return nil, err
	}
	var c struct {
		Parents []struct {
			Hash string `json:"hash"`
		} `json:"parents"`
	}
	if err := a.get(ctx, u, &c); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(c.Parents))
	for _, p := range c.Parents {
		if !fullSHA.MatchString(p.Hash) {
			return nil, errUnreadable
		}
		out = append(out, p.Hash)
	}
	return out, nil
}

// mergeBase reads the best common ancestor of a commit and a branch, in full.
func (a *Adapter) mergeBase(ctx context.Context, repoID, sha, branch string) (string, error) {
	u, err := a.repoURL(repoID, "merge-base", sha+".."+branch)
	if err != nil {
		return "", err
	}
	var c struct {
		Hash string `json:"hash"`
	}
	if err := a.get(ctx, u, &c); err != nil {
		return "", err
	}
	if !fullSHA.MatchString(c.Hash) {
		return "", errUnreadable
	}
	return c.Hash, nil
}

type moveStatJSON struct {
	Status string                 `json:"status"`
	Old    *struct{ Path string } `json:"old"`
	New    *struct{ Path string } `json:"new"`
}

// moveStatus are the statuses of a changed file the diff is matched to.
var moveStatus = map[string]bool{"added": true, "removed": true, "modified": true, "renamed": true}

// ownDiff reads a commit's own changes: the diff from its merge base with
// the branch. The diffstat names the files (and renames); the patch text
// is matched to them by its "diff --git" line. Anything not read leaves
// Complete false.
func (a *Adapter) ownDiff(ctx context.Context, repoID, sha, branch string) (codehost.OwnDiff, error) {
	out := codehost.OwnDiff{Files: map[string]string{}}
	mb, err := a.mergeBase(ctx, repoID, sha, branch)
	if err != nil {
		return out, err
	}
	out.MergeBase = mb
	spec := sha + ".." + mb // the changes of sha, seen from the merge base (topic=false: a plain diff)
	su, err := a.repoURL(repoID, "diffstat", spec)
	if err != nil {
		return out, err
	}
	stat, err := list[moveStatJSON](ctx, a, withQuery(su, url.Values{"topic": {"false"}, "pagelen": {strconv.Itoa(diffPageLen)}}))
	if err != nil {
		return out, err
	}
	du, err := a.repoURL(repoID, "diff", spec)
	if err != nil {
		return out, err
	}
	r, err := a.request(ctx, withQuery(du, url.Values{"topic": {"false"}}))
	if err != nil {
		return out, err
	}
	resp, err := a.client.Do(ctx, r)
	if err != nil {
		return out, fail(err)
	}
	if resp.Status < 200 || resp.Status >= 300 {
		return out, errUnreadable
	}
	limit := a.client.MaxBody
	if limit <= 0 {
		limit = integration.DefaultMaxBody
	}
	cut := int64(len(resp.Body)) >= limit
	patches := splitDiff(string(resp.Body), cut)
	out.Complete = !stat.More && !cut && len(stat.Items) > 0
	for _, f := range stat.Items {
		var oldP, newP string
		if f.Old != nil {
			oldP = f.Old.Path
		}
		if f.New != nil {
			newP = f.New.Path
		}
		names := []string{newP}
		if f.Status == "renamed" && oldP != "" && oldP != newP {
			names = []string{newP, oldP}
		} else if newP == "" {
			names = []string{oldP}
		}
		patch, ok := "", false
		if moveStatus[f.Status] && (newP != "" || oldP != "") {
			a, b := oldP, newP
			if a == "" {
				a = b
			}
			if b == "" {
				b = a
			}
			patch, ok = patches["a/"+a+" b/"+b]
		}
		old := ""
		if f.Status == "renamed" && oldP != newP {
			old = oldP
		}
		id := ""
		if ok && patch != "" {
			id = codehost.PatchID(f.Status, old, patch)
		} else {
			out.Complete = false
		}
		for _, n := range names {
			if n != "" {
				out.Files[n] = id
			}
		}
	}
	if len(out.Files) == 0 {
		out.Complete = false
	}
	return out, nil
}

// splitDiff cuts a git-style diff into its files' patches, keyed by what
// follows "diff --git " on the file's first line ("a/old b/new"). A patch
// keeps only what the change says: its mode and rename lines and its hunks,
// not the blob hashes or the similarity score, which differ between two
// views of the same change. A binary file's patch is left out (unread), and
// so is the last file of a diff that was cut short.
func splitDiff(diff string, cut bool) map[string]string {
	out := map[string]string{}
	var key string
	var b strings.Builder
	binary, hunks := false, false
	flush := func(last bool) {
		if key != "" && !binary && !(last && cut) {
			out[key] = b.String()
		}
		key, binary, hunks = "", false, false
		b.Reset()
	}
	for line := range strings.Lines(diff) {
		l := strings.TrimSuffix(line, "\n")
		if rest, ok := strings.CutPrefix(l, "diff --git "); ok { // inside a hunk every line starts with +, - or a space
			flush(false)
			key = rest
			continue
		}
		if key == "" {
			continue
		}
		if strings.HasPrefix(l, "Binary files ") || strings.HasPrefix(l, "GIT binary patch") {
			binary = true
			continue
		}
		if hunks || strings.HasPrefix(l, "@@") {
			hunks = true
			b.WriteString(line)
			continue
		}
		for _, p := range []string{"old mode", "new mode", "new file mode", "deleted file mode", "rename from", "rename to"} {
			if strings.HasPrefix(l, p) {
				b.WriteString(line)
				break
			}
		}
	}
	flush(true)
	return out
}
