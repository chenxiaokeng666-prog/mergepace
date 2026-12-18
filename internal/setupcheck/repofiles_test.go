package setupcheck

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/repofiles"
)

// rfake counts every read RepoFiles makes.
type rfake struct {
	tree                     *codehost.Tree
	treeOK                   bool
	gi                       GitignoreRead
	giErr                    error
	ci, ciKnown              bool
	treeReads, giReads, ciRs atomic.Int32
	etags                    []string
	since                    time.Time
}

func (f *rfake) input(round uint64) RepoFilesInput {
	return RepoFilesInput{
		Repo: "o/r", Round: round,
		Now: func() time.Time { return time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC) },
		Tree: func(context.Context, string) (*codehost.Tree, bool) {
			f.treeReads.Add(1)
			return f.tree, f.treeOK
		},
		Gitignore: func(_ context.Context, _, etag string) (GitignoreRead, error) {
			f.giReads.Add(1)
			f.etags = append(f.etags, etag)
			return f.gi, f.giErr
		},
		CIRan: func(_ context.Context, _ string, since time.Time) (bool, bool) {
			f.ciRs.Add(1)
			f.since = since
			return f.ci, f.ciKnown
		},
		Host:  integration.Spec{HostFolder: ".host"},
		Kinds: []integration.Spec{{InstructionFiles: []string{"TOOL.md"}}, {InstructionFiles: []string{"tool.md", "OTHER.md"}}, {}},
	}
}

func goodFake() *rfake {
	return &rfake{
		tree: codehost.NewTree([]string{
			"README.md", "LICENSE", "AGENTS.md", "docs/guide.md", ".host/CODEOWNERS",
			".host/ISSUE_TEMPLATE/bug.md", "src/a.go",
		}, true),
		treeOK: true,
		gi:     GitignoreRead{Found: true, ETag: `"v1"`, Body: []byte(".env*\n*.pem\n")},
		ci:     true, ciKnown: true,
	}
}

func byKind(rs []repofiles.Result) map[string]repofiles.Result {
	m := map[string]repofiles.Result{}
	for _, r := range rs {
		m[r.Kind] = r
	}
	return m
}

func TestRepoFilesPresentAndMissing(t *testing.T) {
	t.Parallel()
	f := goodFake()
	got := byKind(RepoFiles(context.Background(), f.input(1)))
	for k, want := range map[string]repofiles.Status{
		"agents": repofiles.Present, "readme": repofiles.Present, "license": repofiles.Present,
		"codeowners": repofiles.Present, "issue_templates": repofiles.Present, "gitignore_secrets": repofiles.Present,
		"contributing": repofiles.Missing, "security": repofiles.Missing, "pr_template": repofiles.Missing,
		"editorconfig": repofiles.Missing,
	} {
		if got[k].Status != want {
			t.Errorf("%s: %v (%s), want %v", k, got[k].Status, got[k].Why, want)
		}
	}
	if p := got["codeowners"].Paths; len(p) != 1 || p[0] != ".host/CODEOWNERS" {
		t.Errorf("codeowners found at %v", p)
	}
	// The CI window is 30 days back from the clock.
	if want := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC); !f.since.Equal(want) {
		t.Errorf("CI asked since %v, want %v", f.since, want)
	}
}

func TestRepoFilesVendorFilesOnly(t *testing.T) {
	t.Parallel()
	f := goodFake()
	f.tree = codehost.NewTree([]string{"TOOL.md", "README.md"}, true)
	got := byKind(RepoFiles(context.Background(), f.input(1)))["agents"]
	if got.Status != repofiles.Missing || len(got.VendorFiles) != 1 || got.VendorFiles[0] != "TOOL.md" {
		t.Fatalf("agents %+v: want missing with TOOL.md found", got)
	}
}

func TestRepoFilesVendorFilesDedupedAndSorted(t *testing.T) {
	t.Parallel()
	in := goodFake().input(1)
	got := vendorFiles(in.Kinds)
	if strings.Join(got, ",") != "OTHER.md,TOOL.md" {
		t.Fatalf("vendor files %v", got)
	}
}

// Anything unreadable is "Can't check", never "missing".
func TestRepoFilesCantCheck(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(*rfake)
		kinds  []string
		fine   []string
	}{
		"no tree kept": {func(f *rfake) { f.treeOK = false }, []string{"agents", "readme", "contributing", "editorconfig"}, []string{"gitignore_secrets"}},
		"tree cut short": {func(f *rfake) {
			f.tree = codehost.NewTree([]string{"README.md"}, false)
		}, []string{"agents", "readme", "license"}, nil},
		"gitignore unreadable": {func(f *rfake) { f.giErr = errors.New("down") }, []string{"gitignore_secrets"}, []string{"readme", "agents"}},
		"etag with nothing kept": {func(f *rfake) {
			f.gi = GitignoreRead{NotModified: true}
		}, []string{"gitignore_secrets"}, nil},
		"gitignore too long": {func(f *rfake) {
			f.gi = GitignoreRead{Found: true, Body: []byte(strings.Repeat("x\n", maxGitignoreLines+1))}
		}, []string{"gitignore_secrets"}, nil},
	} {
		f := goodFake()
		c.change(f)
		got := byKind(RepoFiles(context.Background(), f.input(1)))
		for _, k := range c.kinds {
			if got[k].Status != repofiles.CantCheck {
				t.Errorf("%s: %s is %v, want can't check", name, k, got[k].Status)
			}
		}
		for _, k := range c.fine {
			if got[k].Status == repofiles.CantCheck {
				t.Errorf("%s: %s can't check, but needs nothing that failed", name, k)
			}
		}
	}
}

func TestRepoFilesCI(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ran, known bool
		want       repofiles.Tri
	}{"ran": {true, true, repofiles.Yes}, "none ran": {false, true, repofiles.No}, "unknown": {true, false, repofiles.Unknown}} {
		f := goodFake()
		f.ci, f.ciKnown = c.ran, c.known
		if got := new(RepoFilesReader).Facts(context.Background(), f.input(1)).CIRan; got != c.want {
			t.Errorf("%s: CIRan %v, want %v", name, got, c.want)
		}
	}
	in := goodFake().input(1)
	in.CIRan = nil
	if got := new(RepoFilesReader).Facts(context.Background(), in).CIRan; got != repofiles.Unknown {
		t.Errorf("no CI reader: %v", got)
	}
}

// A missing .gitignore is a fact; a tree with no docs folder has a readable,
// empty docs.
func TestRepoFilesMissingGitignore(t *testing.T) {
	t.Parallel()
	f := goodFake()
	f.gi = GitignoreRead{}
	got := byKind(RepoFiles(context.Background(), f.input(1)))["gitignore_secrets"]
	if got.Status != repofiles.Missing {
		t.Fatalf("%+v", got)
	}
}

// The .gitignore is read once per round, asked for again with its ETag in
// the next one, and an unchanged file costs nothing more.
func TestRepoFilesGitignoreOncePerRoundWithETag(t *testing.T) {
	t.Parallel()
	f := goodFake()
	rd := new(RepoFilesReader)
	ctx := context.Background()
	rd.RepoFiles(ctx, f.input(1))
	rd.RepoFiles(ctx, f.input(1))
	if n := f.giReads.Load(); n != 1 {
		t.Fatalf("%d reads in one round, want 1", n)
	}
	f.gi = GitignoreRead{NotModified: true}
	got := byKind(rd.RepoFiles(ctx, f.input(2)))
	if n := f.giReads.Load(); n != 2 || f.etags[1] != `"v1"` {
		t.Fatalf("reads %d, etags %q: want one more read asking with the ETag", n, f.etags)
	}
	if got["gitignore_secrets"].Status != repofiles.Present {
		t.Fatalf("an unchanged file should keep its lines: %+v", got["gitignore_secrets"])
	}
	// A changed file replaces them.
	f.gi = GitignoreRead{Found: true, ETag: `"v2"`, Body: []byte("bin/\n")}
	got = byKind(rd.RepoFiles(ctx, f.input(3)))
	if got["gitignore_secrets"].Status != repofiles.Missing {
		t.Fatalf("a changed file is read again: %+v", got["gitignore_secrets"])
	}
	// A failed read in a later round forgets nothing but says can't check.
	f.giErr = errors.New("down")
	if byKind(rd.RepoFiles(ctx, f.input(4)))["gitignore_secrets"].Status != repofiles.CantCheck {
		t.Fatal("a failed read is can't check")
	}
	if f.etags[len(f.etags)-1] != `"v2"` {
		t.Fatalf("etags %q", f.etags)
	}
}

// RepoFiles asks the readers for what is kept; it reads the tree and the CI
// runs once each, through the function values only, and the host's
// folder is read from the same tree.
func TestRepoFilesOneTreeAndCIRead(t *testing.T) {
	t.Parallel()
	f := goodFake()
	RepoFiles(context.Background(), f.input(1))
	if f.treeReads.Load() != 1 || f.ciRs.Load() != 1 {
		t.Fatalf("tree %d, CI %d reads, want 1 each", f.treeReads.Load(), f.ciRs.Load())
	}
}

// Over the tree's cap only the deepest entries are lost: a folder the kept
// entries can't vouch for is unreadable; one they do vouch for is read.
func TestRepoFilesCappedTree(t *testing.T) {
	t.Parallel()
	var paths []string
	for i := range codehost.MaxTreeEntries + 50 {
		paths = append(paths, "d/e/f/"+strings.Repeat("x", 1+i%7)+string(rune('a'+i%26))+strings.Repeat("y", i/26)+".txt")
	}
	paths = append(paths, "README.md")
	tree := codehost.NewTree(paths, true)
	if tree.Whole() {
		t.Fatal("test tree should be over the cap")
	}
	f := goodFake()
	f.tree = tree
	got := byKind(RepoFiles(context.Background(), f.input(1)))
	if got["readme"].Status != repofiles.Present {
		t.Errorf("a root file kept under the cap is present: %+v", got["readme"])
	}
	if got["license"].Status != repofiles.Missing {
		t.Errorf("shallow entries are all kept, so the root is vouched for: %+v", got["license"])
	}
	// Everything kept is as deep as the cap allows, so a folder at that depth can't be vouched for.
	if got["contributing"].Status == repofiles.CantCheck {
		t.Errorf("root files are shallower than the kept ones: %+v", got["contributing"])
	}
}

func TestRepoFilesNoReaders(t *testing.T) {
	t.Parallel()
	for _, r := range RepoFiles(context.Background(), RepoFilesInput{Repo: "o/r"}) {
		if r.Status != repofiles.CantCheck {
			t.Errorf("%s: %v with nothing read, want can't check", r.Kind, r.Status)
		}
	}
}

func TestRepoFilesKeepsBoundedRepos(t *testing.T) {
	t.Parallel()
	f := goodFake()
	rd := new(RepoFilesReader)
	for i := range maxGitignoreRepos + 20 {
		in := f.input(1)
		in.Repo = "o/r" + string(rune('a'+i%26)) + strings.Repeat("z", i/26)
		rd.RepoFiles(context.Background(), in)
	}
	if len(rd.byRepo) > maxGitignoreRepos || len(rd.order) != len(rd.byRepo) {
		t.Fatalf("%d kept, %d ordered", len(rd.byRepo), len(rd.order))
	}
}

func TestRepoFilesVendorFileInOwnFolder(t *testing.T) {
	t.Parallel()
	f := goodFake()
	f.tree = codehost.NewTree([]string{"README.md", ".tool/rules/a.md", ".deep/nested/RULES.md"}, true)
	in := f.input(1)
	in.Kinds = []integration.Spec{{InstructionFiles: []string{".tool/rules/", ".deep/nested/RULES.md", "TOOL.md"}}}
	got := byKind(RepoFiles(context.Background(), in))["agents"]
	if got.Status != repofiles.Missing || strings.Join(got.VendorFiles, ",") != ".deep/nested/RULES.md,.tool/rules/" {
		t.Fatalf("agents %+v: want missing with both vendor files found", got)
	}
}
