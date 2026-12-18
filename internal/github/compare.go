package github

import (
	"context"
	"net/url"

	"github.com/mergepace/mergepace/internal/codehost"
)

// compareFilesMax is how many changed files GitHub's compare lists at most:
// a list that long may be cut short.
const compareFilesMax = 300

// Compare is what changed on a branch between two of its commits, as
// CompareCommits reads it.
type Compare struct {
	// Status is GitHub's: "ahead" (head has commits base doesn't),
	// "identical", "behind" or "diverged" (base isn't an ancestor of head:
	// the branch was rewritten).
	Status string
	// AheadBy is how many commits head has that base doesn't.
	AheadBy int
	// Commits are those commits' SHAs, oldest first: at most the first
	// page of them (100), so fewer than AheadBy on a long gap.
	Commits []string
	// Files are the paths the commits change (both names of a renamed
	// file). FilesComplete is false when GitHub may have cut the list
	// short (it lists at most compareFilesMax): then a path left out may
	// be changed too.
	Files         []string
	FilesComplete bool
	// MergeBase is the commit the comparison starts from: the merge base
	// of base and head.
	MergeBase string
	// Patches maps each path in Files to its patch's codehost.PatchID; ""
	// when GitHub gave neither a patch nor the file's blob (a removed or
	// very large file). The patch text itself is hashed on the spot and
	// never kept.
	Patches map[string]string
}

// CompareCommits reads what changed from base to head (GET
// /repos/{o}/{r}/compare/{base}...{head}, the first page only: GitHub lists
// the changed files there alone). For full SHAs the answer never changes.
func (c *Client) CompareCommits(ctx context.Context, owner, name, base, head string) (Compare, error) {
	var b struct {
		Status  string `json:"status"`
		AheadBy int    `json:"ahead_by"`
		Commits []struct {
			SHA string `json:"sha"`
		} `json:"commits"`
		MergeBase struct {
			SHA string `json:"sha"`
		} `json:"merge_base_commit"`
		Files []struct {
			Filename         string  `json:"filename"`
			PreviousFilename string  `json:"previous_filename"`
			Status           string  `json:"status"`
			SHA              string  `json:"sha"`
			Patch            *string `json:"patch"`
		} `json:"files"`
	}
	path := repoPath(owner, name) + "/compare/" + url.PathEscape(base) + "..." + url.PathEscape(head) + "?per_page=100"
	if err := c.get(ctx, path, &b); err != nil {
		return Compare{}, err
	}
	out := Compare{Status: b.Status, AheadBy: b.AheadBy, FilesComplete: len(b.Files) < compareFilesMax,
		MergeBase: b.MergeBase.SHA, Patches: make(map[string]string, len(b.Files))}
	for _, cm := range b.Commits {
		out.Commits = append(out.Commits, cm.SHA)
	}
	for _, f := range b.Files {
		prev := f.PreviousFilename
		if prev == f.Filename {
			prev = ""
		}
		id := patchID(f.Status, prev, f.Patch, f.SHA)
		out.Files = append(out.Files, f.Filename)
		out.Patches[f.Filename] = id
		if prev != "" {
			out.Files = append(out.Files, prev)
			out.Patches[prev] = id
		}
	}
	return out, nil
}

// patchID is a compared file's codehost.PatchID: from its patch, or, when
// GitHub left the patch out (a binary file, a rename with no changes, a
// very large diff), from the blob it ends with, so only the same content
// reads the same. "" when GitHub gave neither: unread.
func patchID(status, prev string, patch *string, blob string) string {
	switch {
	case patch != nil:
		return codehost.PatchID(status, prev, *patch)
	case blob != "" && status != "removed":
		// A real patch's lines start with "+", "-", " ", "\\" or "@@", so
		// this line never matches one.
		return codehost.PatchID(status, prev, "blob "+blob)
	}
	return ""
}
