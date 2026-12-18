package github

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// Full SHAs for the kept-answer tests.
var (
	shaA = strings.Repeat("a", 40)
	shaB = strings.Repeat("b", 40)
	shaC = strings.Repeat("c", 40)
)

// commitHost is a fake GitHub for PullChangesAt and CommitAccounts that
// counts the requests by path. fail, when it gives a status, answers that
// path with it.
type commitHost struct {
	mu    sync.Mutex
	reads map[string]int
	fail  func(path string) int
	files string // pulls/N/files answer
	tree  string // git/trees/<sha> answer
	// noModules: no commit has a .gitmodules (contents/.gitmodules is
	// 404), so no tree is read; otherwise every commit has one.
	noModules bool
}

func (h *commitHost) count(path string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reads[path]
}

func (h *commitHost) total() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, v := range h.reads {
		n += v
	}
	return n
}

func newCommitHost(t *testing.T, clk *clock) (*commitHost, *Client) {
	t.Helper()
	h := &commitHost{
		reads: map[string]int{},
		files: `[{"filename":"a.go","patch":"@@ -1 +1 @@\n-x\n+y"},{"filename":"pic.png"}]`,
		tree:  `{"tree":[{"path":"pic.png","type":"blob"}]}`,
	}
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.reads[r.URL.Path]++
		fail := h.fail
		files, tree, noModules := h.files, h.tree, h.noModules
		h.mu.Unlock()
		if fail != nil {
			if st := fail(r.URL.Path); st != 0 {
				if st == http.StatusTooManyRequests {
					w.Header().Set("Retry-After", "60")
				}
				http.Error(w, `{"message":"boom"}`, st)
				return
			}
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/files"):
			fmt.Fprint(w, files)
		case strings.Contains(r.URL.Path, "/git/trees/"):
			fmt.Fprint(w, tree)
		case strings.HasSuffix(r.URL.Path, "/contents/.gitmodules"):
			if noModules {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, `{"type":"file"}`)
		case strings.Contains(r.URL.Path, "/commits/"):
			fmt.Fprint(w, `{"author":{"login":"ann","id":7},"committer":{"login":"bob","id":8}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), Log: quiet}
	if clk != nil {
		c.Now = clk.now
	}
	return h, c
}

// A second PullChangesAt for the same repository, pull request, head and
// base asks GitHub nothing; any other one reads again.
func TestPullChangesAtKept(t *testing.T) {
	t.Parallel()
	h, c := newCommitHost(t, nil)
	ctx := context.Background()
	first, err := c.PullChangesAt(ctx, "o", "r", 5, shaA, shaB)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a.go", "pic.png"}; !reflect.DeepEqual(first.Files, want) || first.Submodules != nil {
		t.Fatalf("got %+v", first)
	}
	reads := h.total()
	if reads != 3 { // the files, head's .gitmodules and tree (pic.png has no patch)
		t.Fatalf("%d reads, want 3", reads)
	}
	first.Files[0] = "changed.go" // a caller's change doesn't reach the kept answer
	again, err := c.PullChangesAt(ctx, "O", "R", 5, shaA, shaB)
	if err != nil {
		t.Fatal(err)
	}
	if h.total() != reads {
		t.Fatalf("the same head and base read again: %d reads", h.total())
	}
	if again.Files[0] != "a.go" || again.Entries != 2 {
		t.Fatalf("kept answer changed: %+v", again)
	}
	for name, call := range map[string]func() error{
		"other head":   func() error { _, err := c.PullChangesAt(ctx, "o", "r", 5, shaC, shaB); return err },
		"other base":   func() error { _, err := c.PullChangesAt(ctx, "o", "r", 5, shaA, shaC); return err },
		"other pull":   func() error { _, err := c.PullChangesAt(ctx, "o", "r", 6, shaA, shaB); return err },
		"other repo":   func() error { _, err := c.PullChangesAt(ctx, "o", "renamed", 5, shaA, shaB); return err },
		"other owner":  func() error { _, err := c.PullChangesAt(ctx, "moved", "r", 5, shaA, shaB); return err },
		"branch names": func() error { _, err := c.PullChangesAt(ctx, "o", "r", 7, "main", shaB); return err },
	} {
		before := h.total()
		if err := call(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if h.total() == before {
			t.Errorf("%s: served a kept answer", name)
		}
	}
	// A ref that isn't a full SHA is never kept: it moves.
	before := h.total()
	if _, err := c.PullChangesAt(ctx, "o", "r", 7, "main", shaB); err != nil {
		t.Fatal(err)
	}
	if h.total() == before {
		t.Error("an answer for a branch name was kept")
	}
	// No base SHA: not kept either.
	for range 2 {
		before := h.total()
		if _, err := c.PullChangesAt(ctx, "o", "r", 8, shaA, ""); err != nil {
			t.Fatal(err)
		}
		if h.total() == before {
			t.Error("an answer without a base SHA was kept")
		}
	}
}

// Another host (another Client's address) never gets these answers, even
// for the same repository and SHAs: each Client keeps its own, and keys
// name the host.
func TestCommitKeptKeyNamesHost(t *testing.T) {
	t.Parallel()
	c := &Client{BaseURL: "https://ghe.example.com/api/v3"}
	d := &Client{BaseURL: "https://api.github.com"}
	if c.changesKey("o", "r", 5, shaA, shaB) == d.changesKey("o", "r", 5, shaA, shaB) ||
		c.accountsKey("o", "r", shaA) == d.accountsKey("o", "r", shaA) {
		t.Fatal("keys don't name the host")
	}
	if c.changesKey("o", "r/x", 5, shaA, shaB) == c.changesKey("o/r", "x", 5, shaA, shaB) {
		t.Fatal("keys of two repositories meet")
	}
}

// An error, a rate-limited answer or a tree that can't be read or was
// cut short isn't kept: the next call reads again.
func TestPullChangesAtNotKept(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, tc := range map[string]struct {
		fail func(path string) int
		tree string
	}{
		"files error": {fail: func(p string) int {
			if strings.HasSuffix(p, "/files") {
				return http.StatusInternalServerError
			}
			return 0
		}},
		"files rate limited": {fail: func(p string) int {
			if strings.HasSuffix(p, "/files") {
				return http.StatusTooManyRequests
			}
			return 0
		}},
		"tree error": {fail: func(p string) int {
			if strings.Contains(p, "/git/trees/") {
				return http.StatusBadGateway
			}
			return 0
		}},
		"tree cut short": {tree: `{"truncated":true,"tree":[{"path":"pic.png","type":"blob"}]}`},
	} {
		clk := &clock{time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)}
		h, c := newCommitHost(t, clk)
		h.fail = tc.fail
		if tc.tree != "" {
			h.tree = tc.tree
		}
		c.PullChangesAt(ctx, "o", "r", 5, shaA, shaB)
		before := h.total()
		// After the rate limit's wait, still within the kept time.
		clk.t = clk.t.Add(2 * time.Minute)
		h.mu.Lock()
		h.fail = nil
		h.mu.Unlock()
		if _, err := c.PullChangesAt(ctx, "o", "r", 5, shaA, shaB); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if h.total() == before {
			t.Errorf("%s: the answer was kept", name)
		}
	}
}

// The base's tree unreadable (read for a file head's tree doesn't have)
// isn't kept either.
func TestPullChangesAtBaseTreeNotKept(t *testing.T) {
	t.Parallel()
	h, c := newCommitHost(t, nil)
	h.files = `[{"filename":"gone.png"}]`
	h.tree = `{"tree":[{"path":"other","type":"blob"}]}`
	base := "/repos/o/r/git/trees/" + shaB
	h.fail = func(p string) int {
		if p == base {
			return http.StatusInternalServerError
		}
		return 0
	}
	ctx := context.Background()
	ch, err := c.PullChangesAt(ctx, "o", "r", 5, shaA, shaB)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ch.Submodules, []string{"gone.png"}) {
		t.Fatalf("submodules %v, want gone.png (fail closed)", ch.Submodules)
	}
	// Counted per call, not per request: a retried failing read sends more
	// than one request.
	read := h.count(base)
	if _, err := c.PullChangesAt(ctx, "o", "r", 5, shaA, shaB); err != nil {
		t.Fatal(err)
	}
	if h.count(base) == read {
		t.Errorf("base tree read %d times and not again (not kept)", read)
	}
}

// A list of 3,000 entries, which GitHub may have cut short, isn't kept.
func TestPullChangesAtFullListNotKept(t *testing.T) {
	t.Parallel()
	var page strings.Builder
	page.WriteString("[")
	for i := range 100 {
		if i > 0 {
			page.WriteString(",")
		}
		fmt.Fprintf(&page, `{"filename":"f%d","patch":"@@ x"}`, i)
	}
	page.WriteString("]")
	h, c := newCommitHost(t, nil)
	h.files = page.String()
	ctx := context.Background()
	for range 2 {
		ch, err := c.PullChangesAt(ctx, "o", "r", 5, shaA, shaB)
		if err != nil {
			t.Fatal(err)
		}
		if ch.Entries != pullFilesMax {
			t.Fatalf("%d entries, want %d", ch.Entries, pullFilesMax)
		}
	}
	if n := h.count("/repos/o/r/pulls/5/files"); n != 2*pullFilesMax/100 {
		t.Errorf("%d page reads, want %d (not kept)", n, 2*pullFilesMax/100)
	}
}

// A kept answer stands for commitKeptTTL at most.
func TestCommitKeptExpires(t *testing.T) {
	t.Parallel()
	clk := &clock{time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)}
	h, c := newCommitHost(t, clk)
	ctx := context.Background()
	c.PullChangesAt(ctx, "o", "r", 5, shaA, shaB)
	c.CommitAccounts(ctx, "o", "r", shaA)
	before := h.total()
	clk.t = clk.t.Add(commitKeptTTL - time.Second)
	c.PullChangesAt(ctx, "o", "r", 5, shaA, shaB)
	c.CommitAccounts(ctx, "o", "r", shaA)
	if h.total() != before {
		t.Fatal("read again before the kept time ended")
	}
	clk.t = clk.t.Add(time.Second)
	c.PullChangesAt(ctx, "o", "r", 5, shaA, shaB)
	c.CommitAccounts(ctx, "o", "r", shaA)
	if h.total() != before+4 { // files, head's .gitmodules and tree, the commit
		t.Fatalf("%d reads after the kept time, want %d", h.total()-before, 4)
	}
}

// A second CommitAccounts for the same repository and SHA asks GitHub
// nothing; another SHA or repository, or a ref that isn't a SHA, reads
// again; an error or a rate-limited answer isn't kept.
func TestCommitAccountsKept(t *testing.T) {
	t.Parallel()
	clk := &clock{time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)}
	h, c := newCommitHost(t, clk)
	ctx := context.Background()
	commit := "/repos/o/r/commits/" + shaA
	for range 2 {
		a, cm, err := c.CommitAccounts(ctx, "o", "r", shaA)
		if err != nil {
			t.Fatal(err)
		}
		if a != (CommitPerson{"ann", 7}) || cm != (CommitPerson{"bob", 8}) {
			t.Fatalf("got %+v %+v", a, cm)
		}
	}
	if h.count(commit) != 1 {
		t.Fatalf("%d reads, want 1", h.count(commit))
	}
	for name, call := range map[string]func(){
		"other sha":   func() { c.CommitAccounts(ctx, "o", "r", shaB) },
		"other repo":  func() { c.CommitAccounts(ctx, "o", "renamed", shaA) },
		"other owner": func() { c.CommitAccounts(ctx, "moved", "r", shaA) },
		"branch":      func() { c.CommitAccounts(ctx, "o", "r", "main") },
		"branch again": func() {
			c.CommitAccounts(ctx, "o", "r", "main")
		},
	} {
		before := h.total()
		call()
		if h.total() == before {
			t.Errorf("%s: served a kept answer", name)
		}
	}
	for _, st := range []int{http.StatusInternalServerError, http.StatusTooManyRequests} {
		sha := shaC
		if st == http.StatusTooManyRequests {
			sha = strings.Repeat("d", 40)
		}
		path := "/repos/o/r/commits/" + sha
		h.mu.Lock()
		h.fail = func(p string) int {
			if p == path {
				return st
			}
			return 0
		}
		h.mu.Unlock()
		if _, _, err := c.CommitAccounts(ctx, "o", "r", sha); err == nil {
			t.Fatalf("%d: no error", st)
		}
		// Counted per call: a retried failing read sends more than one request.
		failed := h.count(path)
		h.mu.Lock()
		h.fail = nil
		h.mu.Unlock()
		clk.t = clk.t.Add(2 * time.Minute) // past the rate limit's wait
		if _, _, err := c.CommitAccounts(ctx, "o", "r", sha); err != nil {
			t.Fatalf("%d: %v", st, err)
		}
		if h.count(path) == failed {
			t.Errorf("%d: %d reads after the error, want a new read (the error not kept)", st, failed)
		}
	}
}

// The cache keeps at most commitKeptMax answers and drops the oldest
// first; paths past commitKeptBytes drop the oldest too.
func TestCommitCacheCap(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	var k commitCache
	for i := range commitKeptMax + 10 {
		k.put(fmt.Sprint("k", i), commitAnswer{author: CommitPerson{Login: "a", ID: int64(i)}}, now)
	}
	if n := k.len(); n != commitKeptMax {
		t.Fatalf("%d kept, want %d", n, commitKeptMax)
	}
	for i := range 10 {
		if _, ok := k.get(fmt.Sprint("k", i), now); ok {
			t.Errorf("k%d, among the oldest, is still kept", i)
		}
	}
	if a, ok := k.get(fmt.Sprint("k", commitKeptMax+9), now); !ok || a.author.ID != int64(commitKeptMax+9) {
		t.Error("the newest answer isn't kept")
	}
	// Putting a key again doesn't count it twice.
	k.put("k10", commitAnswer{}, now)
	if n := k.len(); n != commitKeptMax {
		t.Fatalf("%d kept after putting a key again, want %d", n, commitKeptMax)
	}

	var b commitCache
	big := make([]string, 1000)
	for i := range big {
		big[i] = strings.Repeat("p", 1000)
	}
	per := len(big) * (1000 + commitPathCost)
	fit := commitKeptBytes / per
	for i := range fit + 3 {
		b.put(fmt.Sprint("b", i), commitAnswer{changes: &PullChanges{Files: big}}, now)
	}
	if b.bytes > commitKeptBytes {
		t.Fatalf("%d bytes kept, past %d", b.bytes, commitKeptBytes)
	}
	if _, ok := b.get("b0", now); ok {
		t.Error("the oldest big answer is still kept")
	}
	if _, ok := b.get(fmt.Sprint("b", fit+2), now); !ok {
		t.Error("the newest big answer isn't kept")
	}
}

// Without a .gitmodules at head or base no file can be a submodule: a
// file without a patch (a picture) read the whole head tree before; now
// one small read per commit, kept, and the base's answer serves the next
// pull request on it.
func TestPullChangesAtNoModulesNoTree(t *testing.T) {
	t.Parallel()
	h, c := newCommitHost(t, nil)
	h.noModules = true
	ctx := context.Background()
	ch, err := c.PullChangesAt(ctx, "o", "r", 5, shaA, shaB)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Submodules != nil || len(ch.Files) != 2 {
		t.Fatalf("got %+v, want two files and no submodule", ch)
	}
	if n := h.count("/repos/o/r/git/trees/" + shaA); n != 0 {
		t.Fatalf("%d head tree reads for a picture, want 0", n)
	}
	if n := h.count("/repos/o/r/contents/.gitmodules"); n != 2 {
		t.Fatalf("%d .gitmodules reads, want 2 (head and base)", n)
	}
	// Another pull request on the same base: only its head is asked.
	if _, err := c.PullChangesAt(ctx, "o", "r", 6, shaC, shaB); err != nil {
		t.Fatal(err)
	}
	if n := h.count("/repos/o/r/contents/.gitmodules"); n != 3 {
		t.Fatalf("%d .gitmodules reads, want 3 (the base's answer kept)", n)
	}
	// .gitmodules that can't be told: the tree is read (fail closed).
	h.mu.Lock()
	h.fail = func(p string) int {
		if strings.HasSuffix(p, "/contents/.gitmodules") {
			return http.StatusBadGateway
		}
		return 0
	}
	h.mu.Unlock()
	shaD, shaE := strings.Repeat("d", 40), strings.Repeat("e", 40)
	if _, err := c.PullChangesAt(ctx, "o", "r", 7, shaD, shaE); err != nil {
		t.Fatal(err)
	}
	if n := h.count("/repos/o/r/git/trees/" + shaD); n != 1 {
		t.Fatalf("%d tree reads when .gitmodules can't be read, want 1", n)
	}
}

// The router's snapshot (PullFilesAt) and the merge decision
// (PullChangesAt) read a pull request's file list once between them for
// one head: before, each read every page. Another head reads again.
func TestPullFilesAtSharedWithDecision(t *testing.T) {
	t.Parallel()
	h, c := newCommitHost(t, nil)
	ctx := context.Background()
	const files = "/repos/o/r/pulls/5/files"
	got, err := c.PullFilesAt(ctx, "o", "r", 5, shaA)
	if err != nil || !reflect.DeepEqual(got, []string{"a.go", "pic.png"}) {
		t.Fatalf("PullFilesAt = %v, %v", got, err)
	}
	ch, err := c.PullChangesAt(ctx, "o", "r", 5, shaA, shaB)
	if err != nil || !reflect.DeepEqual(ch.Files, got) || ch.Entries != 2 {
		t.Fatalf("PullChangesAt = %+v, %v", ch, err)
	}
	if n := h.count(files); n != 1 {
		t.Fatalf("%d file list reads for one head, want 1", n)
	}
	// The decision first (another pull request): the snapshot reuses it,
	// renames listed under both names as before.
	h.mu.Lock()
	h.files = `[{"filename":"b.go","previous_filename":"a.go","patch":"@@ -1 +1 @@\n-x\n+y"}]`
	h.mu.Unlock()
	if _, err := c.PullChangesAt(ctx, "o", "r", 6, shaA, shaB); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.PullFilesAt(ctx, "o", "r", 6, shaA); !reflect.DeepEqual(got, []string{"b.go", "a.go"}) {
		t.Fatalf("kept rename = %v", got)
	}
	if n := h.count("/repos/o/r/pulls/6/files"); n != 1 {
		t.Fatalf("%d file list reads, want 1", n)
	}
	// A new head reads again.
	if _, err := c.PullFilesAt(ctx, "o", "r", 5, shaC); err != nil {
		t.Fatal(err)
	}
	if n := h.count(files); n != 2 {
		t.Fatalf("%d reads after a new head, want 2", n)
	}
}

// A merge decision reads the default branch's head (BranchHead) and then
// its required checks: the branch answer is read once between them (two
// reads of branches/<name> before). Setup's CheckRequired still reads it.
func TestBranchReadOnceForHeadAndRequiredChecks(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	reads := map[string]int{}
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reads[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/repos/o/r/branches/main":
			fmt.Fprint(w, `{"commit":{"sha":"`+shaA+`"},"protected":true,"protection":{"required_status_checks":{"enforcement_level":"everyone","contexts":["ci"],"checks":[{"context":"ci","app_id":5}]}}}`)
		case "/repos/o/r/rules/branches/main":
			fmt.Fprint(w, `[]`)
		default:
			http.NotFound(w, r)
		}
	}))
	clk := &clock{time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)}
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), Log: quiet, Now: clk.now}
	ctx := context.Background()
	if head, err := c.BranchHead(ctx, "o", "r", "main"); err != nil || head != shaA {
		t.Fatalf("BranchHead = %q, %v", head, err)
	}
	apps, err := c.requiredCheckApps(ctx, "o", "r", "main")
	if err != nil || !apps["ci"][5] {
		t.Fatalf("required = %v, %v; want ci from app 5", apps, err)
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return reads["/repos/o/r/branches/main"] }
	if n := count(); n != 1 {
		t.Fatalf("%d branch reads for one decision, want 1", n)
	}
	if st, err := c.CheckRequired(ctx, "o", "r", "main", "ci", 5); err != nil || st != Required {
		t.Fatalf("CheckRequired = %q, %v", st, err)
	}
	if n := count(); n != 2 {
		t.Fatalf("Setup's read used a kept answer: %d branch reads, want 2", n)
	}
	// Past the kept time the decision reads the branch again.
	clk.t = clk.t.Add(requiredTTL)
	if _, err := c.requiredCheckApps(ctx, "o", "r", "main"); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 3 {
		t.Fatalf("%d branch reads after the kept time, want 3", n)
	}
}

// factStore is an in-memory CommitFacts: it counts reads, saves and
// prunes; fail makes every call fail.
type factStore struct {
	mu                   sync.Mutex
	m                    map[[4]string]CommitFact
	reads, saves, prunes int
	fail                 bool
}

func newFactStore() *factStore { return &factStore{m: map[[4]string]CommitFact{}} }

func (s *factStore) CommitFact(_ context.Context, api, repo, kind, key string, _ time.Time) (CommitFact, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if s.fail {
		return CommitFact{}, false, fmt.Errorf("no database")
	}
	f, ok := s.m[[4]string{api, repo, kind, key}]
	return f, ok, nil
}

func (s *factStore) SaveCommitFact(_ context.Context, f CommitFact, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saves++
	if s.fail {
		return fmt.Errorf("no database")
	}
	f.Body = slices.Clone(f.Body)
	s.m[[4]string{f.API, f.Repo, f.Kind, f.Key}] = f
	return nil
}

func (s *factStore) PruneCommitFacts(context.Context, time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prunes++
	return nil
}

func (s *factStore) each(fn func(k [4]string, f *CommitFact)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, f := range s.m {
		fn(k, &f)
		s.m[k] = f
	}
}

// copyOf is another server copy (or the same one restarted): a new Client
// for c's GitHub, with nothing in memory, saving in store.
func copyOf(c *Client, clk *clock, store CommitFacts) *Client {
	n := &Client{BaseURL: c.BaseURL, HTTP: c.HTTP, Log: quiet, Now: clk.now}
	n.KeepCommitFacts(store)
	return n
}

// readAll makes every read whose answer is saved.
func readAll(t *testing.T, c *Client) (PullChanges, CommitPerson, CommitPerson, []string) {
	t.Helper()
	ctx := context.Background()
	ch, err := c.PullChangesAt(ctx, "Acme", "App", 5, shaA, shaB)
	if err != nil {
		t.Fatal(err)
	}
	a, cm, err := c.CommitAccounts(ctx, "acme", "app", shaA)
	if err != nil {
		t.Fatal(err)
	}
	files, err := c.PullFilesAt(ctx, "acme", "app", 5, shaA)
	if err != nil {
		t.Fatal(err)
	}
	return ch, a, cm, files
}

// #3509: with a store, a commit's answers are saved, keyed by the API
// address, the repository as owner/name in lower case and the commits; a
// restart or another copy reads them there and asks GitHub nothing, with
// the same answers.
func TestCommitFactsSaveAndReadBack(t *testing.T) {
	t.Parallel()
	clk := &clock{time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)}
	h, first := newCommitHost(t, clk)
	store := newFactStore()
	first.KeepCommitFacts(store)
	ch, a, cm, files := readAll(t, first)
	reads := h.total()
	if reads == 0 {
		t.Fatal("the first copy asked GitHub nothing")
	}
	var keys []string
	store.each(func(k [4]string, f *CommitFact) {
		if k[0] != first.BaseURL || k[1] != "acme/app" || !f.Saved.Equal(clk.t) {
			t.Errorf("saved %v at %v", k, f.Saved)
		}
		keys = append(keys, k[2]+" "+k[3])
	})
	slices.Sort(keys)
	want := []string{"accounts " + shaA, "changes 5/" + shaA + "/" + shaB, "entries 5/" + shaA, "modules " + shaA}
	if !slices.Equal(keys, want) {
		t.Fatalf("saved %v, want %v", keys, want)
	}

	clk.t = clk.t.Add(commitKeptTTL - time.Second)
	second := copyOf(first, clk, store)
	ch2, a2, cm2, files2 := readAll(t, second)
	if h.total() != reads {
		t.Fatalf("a new copy asked GitHub %d times; want 0", h.total()-reads)
	}
	if !reflect.DeepEqual(ch, ch2) || a != a2 || cm != cm2 || !slices.Equal(files, files2) {
		t.Fatalf("read back %+v %+v %+v %v; want %+v %+v %+v %v", ch2, a2, cm2, files2, ch, a, cm, files)
	}
	// Read back once, the answers are in the copy's memory.
	n := store.reads
	readAll(t, second)
	if store.reads != n || h.total() != reads {
		t.Fatalf("read again: %d store reads, %d GitHub reads", store.reads-n, h.total()-reads)
	}
	// Another GitHub (API address) gets none of them.
	h2, other := newCommitHost(t, clk)
	other.KeepCommitFacts(store)
	readAll(t, other)
	if h2.total() == 0 {
		t.Fatal("another API address was answered from acme/app's saved answers")
	}
}

// #3509: what GitHub can change (a commit's accounts; a pull request's
// file list and changes, listed for its head at the time) stands no longer
// from the store than in memory: commitKeptTTL after GitHub gave it. A
// commit's .gitmodules stands.
func TestCommitFactsExpireAsInMemory(t *testing.T) {
	t.Parallel()
	clk := &clock{time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)}
	h, first := newCommitHost(t, clk)
	store := newFactStore()
	first.KeepCommitFacts(store)
	readAll(t, first)
	reads := h.total()
	modules := func() int {
		return h.count("/repos/acme/app/contents/.gitmodules") + h.count("/repos/Acme/App/contents/.gitmodules")
	}
	commit := "/repos/acme/app/commits/" + shaA
	before := modules()

	clk.t = clk.t.Add(commitKeptTTL)
	second := copyOf(first, clk, store)
	readAll(t, second)
	if got := h.count(commit); got != 2 {
		t.Fatalf("the commit was read %d times; want 2 (its saved accounts expired)", got)
	}
	if got := h.count("/repos/Acme/App/pulls/5/files") + h.count("/repos/acme/app/pulls/5/files"); got != 2 {
		t.Fatalf("the file list was read %d times; want 2 (the saved changes and list expired; read once again)", got)
	}
	if got := modules(); got != before {
		t.Fatalf(".gitmodules read %d more times; want 0 (its saved answer stands)", got-before)
	}
	if h.total() <= reads {
		t.Fatal("nothing read again")
	}

	// An answer saved in the future (another copy's clock) isn't used
	// for what expires.
	store.each(func(k [4]string, f *CommitFact) {
		if k[2] == "accounts" {
			f.Saved = clk.t.Add(time.Minute)
		}
	})
	third := copyOf(first, clk, store)
	if _, _, err := third.CommitAccounts(context.Background(), "acme", "app", shaA); err != nil {
		t.Fatal(err)
	}
	if got := h.count(commit); got != 3 {
		t.Fatalf("the commit was read %d times; want 3 (a saved answer from the future isn't used)", got)
	}
}

// #3509: a store that fails, or an answer it gives that can't be
// understood, reads GitHub (fail closed); an answer that isn't kept (an
// error, a ref that isn't a full SHA) isn't saved either.
func TestCommitFactsFailClosed(t *testing.T) {
	t.Parallel()
	clk := &clock{time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)}
	h, first := newCommitHost(t, clk)
	ctx := context.Background()

	down := newFactStore()
	down.fail = true
	first.KeepCommitFacts(down)
	if _, a, _, _ := readAll(t, first); a.Login != "ann" {
		t.Fatalf("author %+v", a)
	}
	reads := h.total()
	readAll(t, copyOf(first, clk, down))
	if h.total() != 2*reads {
		t.Fatalf("with the store down a new copy asked GitHub %d times; want %d", h.total()-reads, reads)
	}

	store := newFactStore()
	first.KeepCommitFacts(store)
	h.mu.Lock()
	h.fail = func(path string) int {
		if strings.Contains(path, "/commits/") {
			return http.StatusNotFound
		}
		return 0
	}
	h.mu.Unlock()
	if _, _, err := first.CommitAccounts(ctx, "acme", "app", shaC); err == nil {
		t.Fatal("no error")
	}
	h.mu.Lock()
	h.fail = nil
	h.mu.Unlock()
	if _, _, err := first.CommitAccounts(ctx, "acme", "app", "main"); err != nil {
		t.Fatal(err)
	}
	if len(store.m) != 0 {
		t.Fatalf("saved %d answers that aren't kept", len(store.m))
	}

	// Each kind's saved answer, garbled or of another kind, isn't used.
	clean := newFactStore()
	seed := copyOf(first, clk, clean)
	readAll(t, seed)
	for _, body := range []string{`not json`, `{}`, `{"author":{"Login":"x"}}`, `{"modules":"yes"}`, `{"entries":[{"name":""}]}`} {
		bad := newFactStore()
		clean.each(func(k [4]string, f *CommitFact) {
			g := *f
			g.Body = []byte(body)
			bad.m[k] = g
		})
		before := h.total()
		readAll(t, copyOf(first, clk, bad))
		if h.total()-before != reads {
			t.Errorf("saved answers %s: GitHub asked %d times; want %d", body, h.total()-before, reads)
		}
	}
}

// #3509: a Client asks its store to apply its bounds on a save at most
// every commitPruneEvery.
func TestCommitFactsPrunedNowAndThen(t *testing.T) {
	t.Parallel()
	clk := &clock{time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)}
	_, c := newCommitHost(t, clk)
	store := newFactStore()
	c.KeepCommitFacts(store)
	ctx := context.Background()
	c.CommitAccounts(ctx, "acme", "app", shaA)
	c.CommitAccounts(ctx, "acme", "app", shaB)
	if store.prunes != 1 || store.saves != 2 {
		t.Fatalf("%d prunes, %d saves; want 1 and 2", store.prunes, store.saves)
	}
	clk.t = clk.t.Add(commitPruneEvery)
	c.CommitAccounts(ctx, "acme", "app", shaC)
	if store.prunes != 2 {
		t.Fatalf("%d prunes after %v; want 2", store.prunes, commitPruneEvery)
	}
}
