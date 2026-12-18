package setupcheck

import (
	"bytes"
	"context"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/repofiles"
)

// The facts "Repository files" looks at (docs/design/projects, "Files a
// repository should have": Kinds and Facts only), gathered from what
// Mergepace already reads: the default branch's tree it keeps, the CI runs
// it saved, and the one file it has to fetch, the root .gitignore, at most
// once per checker round and with its ETag. Nothing here reads the tree or
// the CI runs itself: the caller passes in readers of what is kept.
//
// Anything unreadable or unknown gives "Can't check" (repofiles), never
// "missing": nobody gets a task from a guess.

const (
	// CIWindow is how far back a CI run on the default branch counts.
	CIWindow = 30 * 24 * time.Hour
	// maxGitignoreLines caps the lines of a .gitignore kept; a longer one
	// is read as far as that, and what is left is unknown, so a kind
	// that needs the whole file says "Can't check".
	maxGitignoreLines = 2000
	// maxGitignoreRepos caps the repositories whose .gitignore is kept; past
	// it the oldest is dropped.
	maxGitignoreRepos = 500
)

// GitignoreRead is one answer to a .gitignore read.
type GitignoreRead struct {
	// NotModified: the file is the one the ETag asked about.
	NotModified bool
	// Found is false when the repository has no .gitignore (not an error).
	Found bool
	// Body is the file, when Found and not NotModified.
	Body []byte
	// ETag is the answer's ETag, "" when it gave none.
	ETag string
}

// RepoFilesInput is what RepoFiles needs. The readers are function values,
// so it has no server wiring: the Setup row wires them.
type RepoFilesInput struct {
	// Repo is owner/name.
	Repo string
	// Round says which checker round this is: a call with the same Round as
	// an earlier one for the repository reads nothing again, and a new Round
	// asks for the file again with its ETag.
	Round uint64
	// Now is the clock; nil uses time.Now.
	Now func() time.Time

	// Tree gives the default branch's tree Mergepace already keeps. It must
	// not read the code host (ok false: none is kept, or it can't be read).
	Tree func(ctx context.Context, repo string) (t *codehost.Tree, ok bool)
	// Gitignore reads the root .gitignore, sending etag ("" for none) so an
	// unchanged file costs nothing.
	Gitignore func(ctx context.Context, repo, etag string) (GitignoreRead, error)
	// CIRan says whether a CI run on the default branch started at or after
	// since, from the runs Mergepace saved; known false when they can't
	// be told (none saved, or the database is off). It must not read the CI.
	CIRan func(ctx context.Context, repo string, since time.Time) (ran, known bool)

	// Host is the git host adapter's Spec: its HostFolder is a folder
	// where a kind also counts. The zero Spec has none.
	Host integration.Spec
	// Kinds are the Specs of the registered launcher kinds: their
	// InstructionFiles are the vendor files.
	Kinds []integration.Spec

	// Registry is the kinds to check; nil is repofiles.Default().
	Registry *repofiles.Registry
}

// RepoFilesReader keeps what RepoFiles reads between rounds: each
// repository's .gitignore with its ETag. The zero value is ready to use and
// safe for concurrent use; it holds at most maxGitignoreRepos repositories
// and nothing a restart can't read again.
type RepoFilesReader struct {
	mu     sync.Mutex
	byRepo map[string]*gitignoreKept
	order  []string // oldest first
}

type gitignoreKept struct {
	round  uint64
	etag   string
	exists bool
	lines  []string
	ok     bool // the file is known (a read worked)
}

// RepoFiles builds the facts and gives one result per kind.
func (rd *RepoFilesReader) RepoFiles(ctx context.Context, in RepoFilesInput) []repofiles.Result {
	reg := in.Registry
	if reg == nil {
		reg = repofiles.Default()
	}
	return reg.Check(rd.Facts(ctx, in))
}

// RepoFiles is RepoFilesReader.RepoFiles with a reader that keeps nothing
// between calls (every call reads the .gitignore; tests and one-off checks).
func RepoFiles(ctx context.Context, in RepoFilesInput) []repofiles.Result {
	return new(RepoFilesReader).RepoFiles(ctx, in)
}

// Facts gathers the facts for in.
func (rd *RepoFilesReader) Facts(ctx context.Context, in RepoFilesInput) repofiles.Facts {
	now := time.Now
	if in.Now != nil {
		now = in.Now
	}
	f := repofiles.Facts{
		Folders:     treeFolders(ctx, in),
		Gitignore:   rd.gitignore(ctx, in),
		VendorFiles: vendorFiles(in.Kinds),
	}
	if in.CIRan != nil {
		if ran, known := in.CIRan(ctx, in.Repo, now().Add(-CIWindow)); known {
			f.CIRan = repofiles.No
			if ran {
				f.CIRan = repofiles.Yes
			}
		}
	}
	return f
}

// VendorFiles is every kind's instruction files, once each, sorted: the
// files that get a pointer to AGENTS.md.
func VendorFiles(kinds []integration.Spec) []string { return vendorFiles(kinds) }

// vendorFiles is every kind's instruction files, once each, sorted.
func vendorFiles(kinds []integration.Spec) []string {
	var out []string
	seen := map[string]bool{}
	for _, k := range kinds {
		for _, f := range k.InstructionFiles {
			if !seen[strings.ToLower(f)] {
				seen[strings.ToLower(f)] = true
				out = append(out, f)
			}
		}
	}
	slices.Sort(out)
	return out
}

// treeFolders lists the root, docs, the host's folder and the folders of the
// vendor instruction files from the kept
// tree. Every folder is unreadable when no tree is kept or the code host
// cut it short; one the kept entries can't vouch for is too.
func treeFolders(ctx context.Context, in RepoFilesInput) []repofiles.Folder {
	dirs := []string{"", "docs"}
	if h := strings.Trim(in.Host.HostFolder, "/"); h != "" && !slices.Contains(dirs, h) {
		dirs = append(dirs, h)
	}
	// Each vendor instruction file is looked for in its own folder too.
	for _, v := range vendorFiles(in.Kinds) {
		d := strings.Trim(path.Dir(strings.TrimSuffix(v, "/")), "/")
		if d != "." && d != "" && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	out := make([]repofiles.Folder, len(dirs))
	for i, d := range dirs {
		out[i] = repofiles.Folder{Path: d}
	}
	if in.Tree == nil {
		return out
	}
	t, ok := in.Tree(ctx, in.Repo)
	if !ok || t == nil || !t.Complete {
		return out
	}
	// A tree over the cap keeps the shallower entries first, so a folder
	// is whole when something deeper than its entries was kept.
	fileDepth, folderDepth := maxDepth(t.Files), maxDepth(t.Folders)
	for i, d := range dirs {
		depth := 0
		if d != "" {
			depth = strings.Count(d, "/") + 1
		}
		if !t.Whole() && (fileDepth <= depth || folderDepth <= depth) {
			continue // might have lost entries: stays unreadable
		}
		out[i].Readable = true
		out[i].Files = children(d, t)
	}
	return out
}

// maxDepth is the most slashes in any of paths (-1 for none).
func maxDepth(paths []string) int {
	m := -1
	for _, p := range paths {
		m = max(m, strings.Count(p, "/"))
	}
	return m
}

// children are the names directly inside dir ("" is the root), a folder's
// with a trailing "/".
func children(dir string, t *codehost.Tree) []string {
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	var out []string
	add := func(paths []string, suffix string) {
		for _, p := range paths {
			name, ok := strings.CutPrefix(p, prefix)
			if ok && name != "" && !strings.Contains(name, "/") {
				out = append(out, name+suffix)
			}
		}
	}
	add(t.Files, "")
	add(t.Folders, "/")
	return out
}

// gitignore reads the root .gitignore at most once per Round, asking for it
// with the ETag of the last read.
func (rd *RepoFilesReader) gitignore(ctx context.Context, in RepoFilesInput) repofiles.Text {
	if in.Gitignore == nil {
		return repofiles.Text{}
	}
	key := strings.ToLower(in.Repo)
	rd.mu.Lock()
	k := rd.byRepo[key]
	rd.mu.Unlock()
	if k != nil && k.round == in.Round && k.ok {
		return k.text()
	}
	etag := ""
	if k != nil && k.ok {
		etag = k.etag
	}
	ans, err := in.Gitignore(ctx, in.Repo, etag)
	if err != nil || (ans.NotModified && (k == nil || !k.ok || etag == "")) {
		return repofiles.Text{} // unreadable: can't check
	}
	next := &gitignoreKept{round: in.Round, ok: true}
	switch {
	case ans.NotModified:
		next.etag, next.exists, next.lines = k.etag, k.exists, k.lines
	case !ans.Found:
		next.etag = ans.ETag
	default:
		next.etag, next.exists = ans.ETag, true
		lines := strings.Split(strings.ReplaceAll(string(bytes.TrimPrefix(ans.Body, []byte("\xef\xbb\xbf"))), "\r\n", "\n"), "\n")
		if len(lines) > maxGitignoreLines {
			// Only part of the file would be seen: a missing line could be in
			// the rest, so it is not a guess to call it missing. Unreadable.
			return repofiles.Text{}
		}
		next.lines = lines
	}
	rd.keep(key, next)
	return next.text()
}

func (k *gitignoreKept) text() repofiles.Text {
	return repofiles.Text{Exists: k.exists, Lines: slices.Clone(k.lines), Readable: true}
}

func (rd *RepoFilesReader) keep(key string, k *gitignoreKept) {
	rd.mu.Lock()
	defer rd.mu.Unlock()
	if rd.byRepo == nil {
		rd.byRepo = map[string]*gitignoreKept{}
	}
	if _, have := rd.byRepo[key]; have {
		rd.order = slices.DeleteFunc(rd.order, func(s string) bool { return s == key })
	} else if len(rd.byRepo) >= maxGitignoreRepos {
		delete(rd.byRepo, rd.order[0])
		rd.order = rd.order[1:]
	}
	rd.byRepo[key] = k
	rd.order = append(rd.order, key)
}
