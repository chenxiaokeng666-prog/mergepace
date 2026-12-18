package sources

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/integration"
)

// gitName is the registered name of the repository source.
const gitName = "git"

// GitReader is what the git source reads through: a code host's reader of
// branches, trees and files. Whoever wires the source gives it one (the
// source makes no calls of its own).
type GitReader interface {
	codehost.TreeReader
	codehost.FileReader
}

// GitRepo is one repository as the code host names it now: its stable ID
// there (it stays the same through a rename or a transfer, and a new
// repository given an old name gets a new one), its owner's ID, its name
// now, whether it is public and its default branch ("" when the answer
// didn't say: it is then asked for).
type GitRepo struct {
	ID, OwnerID   string
	Owner, Name   string
	Public        bool
	DefaultBranch string
}

// GitRepos is the optional part of a GitReader that names repositories by
// their stable ID (docs/design/projects, "Who may read what": git
// references are stored by the referenced repository's ID). Without it a
// reference with a saved ID isn't read (ReadByID).
type GitRepos interface {
	// RepoNamed is the repository with that name now.
	RepoNamed(ctx context.Context, owner, name string) (GitRepo, error)
	// RepoWithID is the repository with id, whatever its name is now; an
	// answer for another ID must be an error.
	RepoWithID(ctx context.Context, id string) (GitRepo, error)
}

// Git reads a file, or the Markdown and text files of a folder, of a
// repository on a code host, as text. Its content is controlled where it
// lives: by the repository's reviews and branch rules. Its version is the
// commit the branch pointed at, and the code host tells Mergepace when the
// branch moves.
type Git struct {
	// Reader reads from the code host; without one, every read says the
	// source isn't connected yet.
	Reader GitReader
}

func init() { Default.Register(&Git{}) }

// Name is "git".
func (*Git) Name() string { return gitName }

// Changes: a push tells Mergepace, so nothing is read on a timer.
func (*Git) Changes() Changes { return ChangesEvent }

// Spec describes the source. The address is the reference's own, so there
// are no options to fill in.
func (*Git) Spec() integration.Spec {
	return integration.Spec{
		Name: gitName, Title: "Repository file", Tagline: "A file or folder in a repository",
		Area: integration.AreaDocSource, Docs: "docs/doc-sources/git.md",
	}
}

// gitAddress is a parsed address.
type gitAddress struct {
	owner, repo string
	path        string // "" is the whole wiki
	branch      string // "" is the repository's default branch
}

const gitAddressHelp = "Use the form owner/repo:path, like acme/handbook:docs/rules.md, with @branch after the path for a branch other than the default, or owner/repo.wiki for a wiki."

var (
	gitPart = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	errGit  = errors.New("That isn't a repository address. " + gitAddressHelp)
)

// parseGit reads an address; the error says in plain words what is wrong.
func parseGit(address string) (gitAddress, error) {
	var a gitAddress
	address = strings.TrimSpace(address)
	if address == "" || len(address) > 1000 {
		return a, errGit
	}
	repoPart, rest, hasPath := strings.Cut(address, ":")
	owner, repo, ok := strings.Cut(repoPart, "/")
	if !ok || !gitPart.MatchString(owner) || !gitPart.MatchString(repo) || owner == "." || owner == ".." || repo == "." || repo == ".." {
		return a, errGit
	}
	a.owner, a.repo = owner, repo
	wiki := strings.HasSuffix(repo, ".wiki") && len(repo) > len(".wiki")
	if !hasPath {
		if !wiki {
			return a, errors.New("Add the file or folder after a colon, like " + repoPart + ":docs/rules.md. " + gitAddressHelp)
		}
		return a, nil
	}
	p, branch, hasBranch := strings.Cut(rest, "@")
	if hasBranch {
		if branch == "" || len(branch) > 200 || strings.HasPrefix(branch, "-") || strings.HasSuffix(branch, "/") ||
			strings.Contains(branch, "..") || strings.ContainsAny(branch, ": \\") || strings.ContainsFunc(branch, isControlRune) {
			return a, errors.New("That branch name can't be used. Give the name of a branch after @, like @main.")
		}
		a.branch = branch
	}
	p = strings.TrimSuffix(p, "/")
	if p == "" && !wiki {
		return a, errors.New("Add the file or folder after the colon, like " + repoPart + ":docs/rules.md. " + gitAddressHelp)
	}
	for _, seg := range strings.Split(p, "/") {
		if p != "" && (seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "\\") || strings.ContainsFunc(seg, isControlRune)) {
			return a, errors.New("That path can't be used: give it without a leading slash, \"..\" or empty parts, like docs/rules.md.")
		}
	}
	if len(p) > 500 {
		return a, errGit
	}
	a.path = p
	return a, nil
}

func isControlRune(r rune) bool { return r < 0x20 || r == 0x7f }

// Check says what is wrong with an address. It makes no call.
func (*Git) Check(address string) error {
	_, err := parseGit(address)
	return err
}

// GitPlace is where a git address reads: its repository (owner/repo, as
// the address names it; a wiki's own repository without ".wiki"), the
// branch after @ ("" for the repository's default branch) and whether it
// is the repository's wiki, which isn't read from a branch pushes go to.
// The error is Check's. It makes no call.
func GitPlace(address string) (repo, branch string, wiki bool, err error) {
	a, err := parseGit(address)
	if err != nil {
		return "", "", false, err
	}
	name, wiki := strings.CutSuffix(a.repo, ".wiki")
	if !wiki || name == "" {
		name, wiki = a.repo, false
	}
	return a.owner + "/" + name, a.branch, wiki, nil
}

// errGitNoReader is a source nobody connected to a code host.
var errGitNoReader = errors.New("Mergepace can't read repository files here yet: connect a code host first.")

// isDocFile says whether a folder's file is read: Markdown and text.
func isDocFile(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown", ".txt":
		return true
	}
	return false
}

// Read reads the file or folder.
func (g *Git) Read(ctx context.Context, address string) (Doc, error) {
	a, err := parseGit(address)
	if err != nil {
		return Doc{}, err
	}
	if g == nil || g.Reader == nil {
		return Doc{}, errGitNoReader
	}
	return g.read(ctx, a, "")
}

// errGitNoIDs is a reader that can't name repositories by their ID.
var errGitNoIDs = errors.New("Mergepace can't read repository files by the repository's ID through this code host yet, so this reference isn't read.")

// GitWant is the repository a read must find (docs/design/projects, "Who
// may read what": same organization only, checked on every read). ID is
// the repository's stable ID saved at its first read ("": a first read, by
// the address's name); OwnerID, required with ID, is the owner ID that
// first read saved, the one the rule allows. Org, when set, is the
// organization the repository must belong to at a first read (the level's;
// "" for the server level, which may name any).
type GitWant struct {
	ID, OwnerID string
	Org         string
}

// GitRefusal is a read that found the reference may not be sent now: its
// repository has another owner than the one the rule allows, or which
// owner it has couldn't be told (fail closed). Nothing is read, and the
// caller stops sending what it holds until a later read passes. Its
// message says why, to follow "Can't send <ref>: ".
type GitRefusal struct{ msg string }

func (e *GitRefusal) Error() string { return e.msg }

// gitMoved is the refusal of a repository with another owner now.
func gitMoved(org string) *GitRefusal {
	next := "Point this reference at a repository the document is in now, or remove it."
	if org != "" {
		next = "Copy the document into a repository of " + org + ", then point this reference there."
	}
	return &GitRefusal{"it moved to another organization. " + next}
}

// ReadByID reads the file or folder of address from the repository
// want.ID names, whatever its name is now, so a renamed repository keeps
// being read and a repository that took over its old name never is. With
// want.ID "", it reads the repository the address names. It returns the
// repository read, for the caller to keep its ID: zero when it couldn't be
// told. A wiki (owner/repo.wiki) is its repository's.
//
// The owner is checked on every read, before any file is read: with an ID,
// a repository whose owner ID isn't want.OwnerID now (transferred) is
// refused with a *GitRefusal, and so is one whose owner can't be read (the
// lookup fails, or answers without an owner): fail closed. At a first
// read with want.Org, a repository the code host answers for another owner
// (transferred, the code host following its move) is refused with nothing
// read and no repository returned. Without GitRepos on the reader, nothing
// is read when an ID or an organization is wanted (the owner can't be
// told), and otherwise the address is read by name, with no repository
// returned.
func (g *Git) ReadByID(ctx context.Context, address string, want GitWant) (Doc, GitRepo, error) {
	a, err := parseGit(address)
	if err != nil {
		return Doc{}, GitRepo{}, err
	}
	if g == nil || g.Reader == nil {
		return Doc{}, GitRepo{}, errGitNoReader
	}
	repos, ok := g.Reader.(GitRepos)
	if !ok {
		if want.ID != "" || want.Org != "" {
			return Doc{}, GitRepo{}, errGitNoIDs
		}
		doc, err := g.read(ctx, a, "")
		return doc, GitRepo{}, err
	}
	name, wiki := strings.CutSuffix(a.repo, ".wiki")
	if !wiki || name == "" {
		name, wiki = a.repo, false
	}
	var repo GitRepo
	if want.ID != "" {
		unchecked := func(why string) error {
			return &GitRefusal{fmt.Sprintf("Mergepace couldn't check which organization the repository it was added for (first %s/%s) belongs to just now (%s), so it isn't sent. It tries again at its next read; if the repository was deleted, remove this reference.", a.owner, a.repo, why)}
		}
		if want.OwnerID == "" {
			return Doc{}, GitRepo{}, unchecked("no owner was saved for it")
		}
		if repo, err = repos.RepoWithID(ctx, want.ID); err == nil && repo.ID != want.ID {
			err = errors.New("the code host answered for another repository")
		}
		if err != nil {
			return Doc{}, GitRepo{}, unchecked(err.Error())
		}
		if repo.OwnerID == "" {
			return Doc{}, GitRepo{}, unchecked("the code host didn't say who owns it")
		}
		if repo.OwnerID != want.OwnerID {
			return Doc{}, GitRepo{}, gitMoved(want.Org)
		}
	} else {
		if repo, err = repos.RepoNamed(ctx, a.owner, name); err != nil {
			return Doc{}, GitRepo{}, fmt.Errorf("Mergepace couldn't read the repository %s/%s. Check the address, and that the connection can see it: %w", a.owner, name, err)
		}
		if repo.ID == "" {
			return Doc{}, GitRepo{}, fmt.Errorf("Mergepace couldn't tell which repository %s/%s is just now. Try again later.", a.owner, name)
		}
		if want.Org != "" && !strings.EqualFold(repo.Owner, want.Org) {
			return Doc{}, GitRepo{}, fmt.Errorf("%s/%s belongs to another organization now, so this reference isn't read. Copy the document into a repository of %s and point the reference there.", a.owner, name, want.Org)
		}
	}
	if !gitPart.MatchString(repo.Owner) || !gitPart.MatchString(repo.Name) {
		return Doc{}, GitRepo{}, fmt.Errorf("Mergepace couldn't tell the name of the repository %s/%s now. Try again later.", a.owner, a.repo)
	}
	a.owner, a.repo = repo.Owner, repo.Name
	defaultBranch := repo.DefaultBranch
	if wiki {
		a.repo += ".wiki"
		defaultBranch = "" // the wiki's own
	}
	doc, err := g.read(ctx, a, defaultBranch)
	return doc, repo, err
}

// read reads the parsed address a through g.Reader. defaultBranch is the
// repository's default branch when it is known already ("": asked for).
func (g *Git) read(ctx context.Context, a gitAddress, defaultBranch string) (Doc, error) {
	var err error
	rd := g.Reader
	branch := a.branch
	if branch == "" {
		branch = defaultBranch
	}
	if branch == "" {
		if branch, err = rd.DefaultBranch(ctx, a.owner, a.repo); err != nil {
			return Doc{}, fmt.Errorf("Mergepace couldn't read the repository %s/%s. Check the address, and that the connection can see it: %w", a.owner, a.repo, err)
		}
		if branch == "" {
			return Doc{}, fmt.Errorf("Mergepace couldn't tell the default branch of %s/%s. Add @branch after the path.", a.owner, a.repo)
		}
	}
	head, err := rd.BranchHead(ctx, a.owner, a.repo, branch)
	if err != nil {
		return Doc{}, fmt.Errorf("Mergepace couldn't read the branch %s of %s/%s. Check the branch name, and that the connection can see the repository: %w", branch, a.owner, a.repo, err)
	}
	if head == "" {
		return Doc{}, fmt.Errorf("The branch %s of %s/%s has no commits to read. Check the branch name.", branch, a.owner, a.repo)
	}
	paths, complete, err := rd.TreePaths(ctx, a.owner, a.repo, head)
	if err != nil {
		return Doc{}, fmt.Errorf("Mergepace couldn't list the files of %s/%s on %s: %w", a.owner, a.repo, branch, err)
	}
	where := fmt.Sprintf("%s/%s on the branch %s", a.owner, a.repo, branch)
	notFound := fmt.Errorf("There is no %q in %s. Check the path and the branch name.", a.path, where)

	// A folder is a path that other paths are under; the whole wiki is
	// the root.
	prefix := a.path + "/"
	var files []string
	isFile, isFolder := false, a.path == ""
	for _, p := range paths {
		rest := p
		if a.path != "" {
			if p == a.path {
				isFile = true
				continue
			}
			var under bool
			if rest, under = strings.CutPrefix(p, prefix); !under {
				continue
			}
		}
		isFolder = true
		if !strings.Contains(rest, "/") && isDocFile(rest) { // its own files, not its subfolders'
			files = append(files, p)
		}
	}
	if isFolder {
		isFile = false // a name with files under it is a folder
	}
	if !isFile && !isFolder && complete {
		return Doc{}, notFound
	}
	if !isFolder {
		// A file (or, when the list was cut short, a path to try).
		body, found, err := rd.ReadFile(ctx, a.owner, a.repo, head, a.path)
		if err != nil {
			return Doc{}, fmt.Errorf("Mergepace couldn't read %q in %s: %w", a.path, where, err)
		}
		if !found {
			return Doc{}, notFound
		}
		text, err := textOf(body)
		if err != nil {
			return Doc{}, err
		}
		return Doc{Title: path.Base(a.path), Text: text, Version: head}, nil
	}

	slices.Sort(files)
	if len(files) == 0 {
		return Doc{}, fmt.Errorf("There are no Markdown or text files (.md or .txt) in %q in %s. Check the path, or give the address of one file.", a.path, where)
	}
	files, note := CapFolder(files)
	var out strings.Builder
	if note != "" {
		out.WriteString(note + "\n\n")
	}
	for _, f := range files {
		if out.Len() >= MaxDocBytes {
			break // the rest would be cut anyway: read no more
		}
		body, found, err := rd.ReadFile(ctx, a.owner, a.repo, head, f)
		if err != nil {
			return Doc{}, fmt.Errorf("Mergepace couldn't read %q in %s: %w", f, where, err)
		}
		if !found {
			continue // gone since the list: the next read has the new list
		}
		text, err := textOf(body)
		if err != nil {
			continue // a file that isn't text is left out of a folder
		}
		fmt.Fprintf(&out, "## %s\n\n%s\n\n", f, strings.TrimSpace(CutText(text)))
	}
	title := path.Base(a.path)
	if a.path == "" {
		title = a.repo
	}
	return Doc{Title: title, Text: strings.TrimSpace(out.String()), Version: head}, nil
}

// textOf is a file's text: it must be valid UTF-8 with no NUL bytes.
func textOf(body []byte) (string, error) {
	if !utf8.Valid(body) || slices.Contains(body, 0) {
		return "", ErrNotText
	}
	return string(body), nil
}
