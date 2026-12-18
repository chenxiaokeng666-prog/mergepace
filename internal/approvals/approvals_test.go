package approvals

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// sharedBE is a Backend kept in another Store's memory, as a database
// every server copy shares would be.
type sharedBE struct {
	s    Store
	adds int
	fail error
}

func (b *sharedBE) Add(ctx context.Context, a Approval) (Approval, bool, error) {
	if b.fail != nil {
		return Approval{}, false, b.fail
	}
	b.adds++
	return b.s.Record(ctx, a)
}

func (b *sharedBE) For(ctx context.Context, repo string, pr int, sha string) ([]Approval, error) {
	if b.fail != nil {
		return nil, b.fail
	}
	return b.s.Lookup(ctx, repo, pr, sha)
}

// #919: approvals made before the database answered move to it; from then
// on two copies on one database count each other's approvals at once, and
// a failing database records and counts nothing.
func TestUseBackend(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	be := &sharedBE{}
	a, b := &Store{}, &Store{}
	a.Add(Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "octo/early", At: now})
	be.fail = errors.New("down")
	if err := a.UseBackend(ctx, be); err == nil || a.Shared() {
		t.Fatal("moved onto a failing database")
	}
	be.fail = nil
	if err := a.UseBackend(ctx, be); err != nil || !a.Shared() || len(a.Pending()) != 0 {
		t.Fatalf("move: %v", err)
	}
	if err := b.UseBackend(ctx, be); err != nil {
		t.Fatal(err)
	}
	if got := b.For("acme/app", 7, "abc"); len(got) != 1 || got[0].Agent != "octo/early" {
		t.Fatalf("copy B, approval made on A before the move: %+v", got)
	}
	if _, clash, err := a.Record(ctx, Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "octo/rev", At: now, TokenNonce: "k1"}); err != nil || clash {
		t.Fatal(clash, err)
	}
	// The same name through another key, on the other copy: a clash.
	if earlier, clash, err := b.Record(ctx, Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "octo/rev", At: now, TokenNonce: "k2"}); err != nil || !clash || earlier.TokenNonce != "k1" {
		t.Fatalf("clash across copies: %+v %v %v", earlier, clash, err)
	}
	if got, err := b.Lookup(ctx, "acme/app", 7, "abc"); err != nil || len(got) != 2 {
		t.Fatalf("copy B counts: %+v %v", got, err)
	}
	be.fail = errors.New("down")
	if _, _, err := a.Record(ctx, Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "octo/r3", At: now}); err == nil {
		t.Fatal("recorded with the database down")
	}
	if got, err := a.Lookup(ctx, "acme/app", 7, "abc"); err == nil || got != nil {
		t.Fatal("approvals counted with the database down")
	}
}

func TestStore(t *testing.T) {
	var none *Store
	if none.For("a/b", 1, "x") != nil || none.Pending() != nil {
		t.Fatal("nil store")
	}
	s := &Store{}
	now := time.Now()
	s.Add(Approval{Repo: "Acme/App", PR: 7, SHA: "abc", Agent: "octo/reviewer", At: now, MakerID: 1})
	s.Add(Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "OCTO/reviewer", At: now, MakerID: 1}) // same: kept once
	s.Add(Approval{Repo: "acme/app", PR: 7, SHA: "def", Agent: "octo/reviewer", At: now, MakerID: 1})
	if got := s.For("ACME/app", 7, "abc"); len(got) != 1 {
		t.Fatalf("for abc: %+v", got)
	}
	if got := s.For("acme/app", 8, "abc"); len(got) != 0 {
		t.Fatal("another pull request")
	}
	if n := len(s.Pending()); n != 2 {
		t.Fatalf("pending %d", n)
	}
	s.Restore([]Approval{{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "octo/reviewer", At: now}, {Repo: "acme/app", PR: 9, SHA: "x", Agent: "octo/r2", At: now}})
	if len(s.Pending()) != 2 || len(s.For("acme/app", 9, "x")) != 1 {
		t.Fatal("restore")
	}
	s.prune(now.Add(Keep + time.Hour))
	if s.count != 0 || len(s.For("acme/app", 9, "x")) != 0 {
		t.Fatal("prune")
	}
}

func TestCounts(t *testing.T) {
	for _, c := range []struct {
		a    Approval
		want bool
	}{
		{Approval{Agent: "rev/reviewer"}, true},                      // connector session
		{Approval{Agent: "reviewer"}, false},                         // unbound bare name: made before binding
		{Approval{Agent: "/reviewer"}, false},                        // no login
		{Approval{Agent: "rev/"}, false},                             // no name
		{Approval{Agent: "reviewer", TokenNonce: "n1"}, true},        // bound to a token
		{Approval{Agent: "rev/reviewer", TokenNonce: "n1"}, true},    // bound to a token with an owner
		{Approval{Agent: "reviewer", TokenNonce: SharedToken}, true}, // the shared token
	} {
		if got := c.a.Counts(); got != c.want {
			t.Errorf("%+v counts: %v, want %v", c.a, got, c.want)
		}
	}
}

func TestAddSameNameOtherBinding(t *testing.T) {
	s := &Store{}
	now := time.Now()
	a := Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "rev/reviewer", At: now, TokenNonce: "k1", MakerID: 5}
	if _, clash := s.Add(a); clash {
		t.Fatal("first approval clashes")
	}
	if _, clash := s.Add(a); clash {
		t.Fatal("the same key again clashes")
	}
	b := a
	b.TokenNonce, b.Agent = "k2", "REV/reviewer"
	if earlier, clash := s.Add(b); !clash || earlier.TokenNonce != "k1" {
		t.Fatalf("another key under the same name: %+v %v", earlier, clash)
	}
	c := a
	c.TokenNonce, c.MakerID = "", 0 // a connector session
	if _, clash := s.Add(c); !clash {
		t.Fatal("a connector session under a key's name doesn't clash")
	}
	if got := s.For("acme/app", 7, "abc"); len(got) != 1 || got[0].TokenNonce != "k1" {
		t.Fatalf("stored: %+v", got)
	}
}

// One stable name with different start IDs is one reviewer at merge time,
// so it clashes through another key and not through the same key.
func TestAddSameNameOtherStartID(t *testing.T) {
	s := &Store{}
	a := Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "rev/reviewer-s-1111", At: time.Now(), TokenNonce: "k1", MakerID: 5}
	if _, clash := s.Add(a); clash {
		t.Fatal("first approval clashes")
	}
	same := a
	same.Agent = "rev/reviewer-s-3333"
	if _, clash := s.Add(same); clash {
		t.Fatal("the same key with another start ID clashes")
	}
	b := a
	b.TokenNonce, b.Agent = "k2", "rev/reviewer-s-2222"
	if earlier, clash := s.Add(b); !clash || earlier.TokenNonce != "k1" {
		t.Fatalf("another key, same stable name, other start ID: %+v %v", earlier, clash)
	}
	if got := s.For("acme/app", 7, "abc"); len(got) != 1 || got[0].Agent != "rev/reviewer-s-1111" {
		t.Fatalf("stored: %+v", got)
	}
}

// An old row that doesn't count (an unbound bare name saved before
// approvals were bound to a token) blocks no new approval under that name,
// at runtime or on Restore (#742).
func TestAddSkipsRowsThatDontCount(t *testing.T) {
	now := time.Now()
	old := Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "reviewer", At: now}
	shared := Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "Reviewer", At: now, TokenNonce: SharedToken}
	s := &Store{}
	s.Restore([]Approval{old})
	if earlier, clash := s.Add(shared); clash {
		t.Fatalf("an old row that doesn't count clashes: %+v", earlier)
	}
	if got := s.For("acme/app", 7, "abc"); len(got) != 2 || !got[1].Counts() {
		t.Fatalf("stored: %+v", got)
	}

	// Exactly the same text as the old row takes its place: the database
	// keeps one row per (repo, pr, sha, agent), and its AddApprovals
	// upgrades that row too, so the approval is kept after a restart. That
	// holds whatever case the repository comes in, as on the code host.
	for _, repo := range []string{"acme/app", "Acme/App"} {
		s := &Store{}
		s.Restore([]Approval{old})
		same := shared
		same.Repo, same.Agent = repo, "reviewer"
		if earlier, clash := s.Add(same); clash {
			t.Fatalf("%s, exact same name: clash with %+v", repo, earlier)
		}
		if got := s.For("acme/app", 7, "abc"); len(got) != 1 || !reflect.DeepEqual(got[0], same) {
			t.Fatalf("%s, stored after the exact same name: %+v", repo, got)
		}
		if got := s.Pending(); len(got) != 1 || !reflect.DeepEqual(got[0], same) {
			t.Fatalf("%s, pending: %+v", repo, got)
		}
		// The same name again through the same key is the same approval.
		if _, clash := s.Add(same); clash || len(s.Pending()) != 1 {
			t.Fatalf("%s, again: clash %v, pending %+v", repo, clash, s.Pending())
		}
	}
	// A counting row of the same stable name through another key still
	// clashes, even when an old row that doesn't count has exactly the new
	// approval's text: the old row is not replaced and nothing changes.
	{
		s := &Store{}
		s.Restore([]Approval{old})
		k2 := Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "reviewer-s-2222", At: now, TokenNonce: "k2"}
		if earlier, clash := s.Add(k2); clash {
			t.Fatalf("k2 over the old row: clash with %+v", earlier)
		}
		before := s.For("acme/app", 7, "abc")
		k1 := Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "reviewer", At: now, TokenNonce: "k1"}
		earlier, clash := s.Add(k1)
		if !clash || !reflect.DeepEqual(earlier, k2) {
			t.Fatalf("k1 under the same stable name: clash %v, earlier %+v", clash, earlier)
		}
		if got := s.For("acme/app", 7, "abc"); !reflect.DeepEqual(got, before) {
			t.Fatalf("stored changed: %+v, was %+v", got, before)
		}
		if got := s.Pending(); len(got) != 1 || !reflect.DeepEqual(got[0], k2) {
			t.Fatalf("pending: %+v", got)
		}
	}
	// The same unbound row again is kept once, not appended.
	u := &Store{}
	u.Restore([]Approval{old, old})
	if earlier, clash := u.Add(old); clash || earlier.Agent != "reviewer" {
		t.Fatalf("same unbound row again: clash %v, earlier %+v", clash, earlier)
	}
	if got := u.For("acme/app", 7, "abc"); len(got) != 1 || len(u.Pending()) != 0 {
		t.Fatalf("unbound row kept as %+v, pending %+v", got, u.Pending())
	}

	// Restore keeps the counting row whichever order the rows come in.
	for _, list := range [][]Approval{{old, shared}, {shared, old}} {
		r := &Store{}
		r.Restore(list)
		n := 0
		for _, a := range r.For("acme/app", 7, "abc") {
			if a.Counts() {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("restore %+v: %d counting rows, want 1", list, n)
		}
	}

	// Restore drops a second saved row differing only by start ID, as Add
	// keeps the first approval of one stable name: one reviewer, one row.
	a := Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "rev/reviewer-s-1111", At: now, TokenNonce: "k1", MakerID: 5}
	b := a
	b.Agent = "rev/reviewer-s-2222"
	r := &Store{}
	r.Restore([]Approval{a, b})
	if got := r.For("acme/app", 7, "abc"); len(got) != 1 || got[0].Agent != "rev/reviewer-s-1111" {
		t.Fatalf("restore, other start ID: %+v", got)
	}
}

// #654: a bound approval counts as its setup group's key when it has one,
// otherwise as its token; an unbound one has none (a group alone doesn't
// make it bound).
func TestApprovalSelfKey(t *testing.T) {
	for _, c := range []struct {
		a    Approval
		want string
	}{
		{Approval{TokenNonce: "n1"}, "n1"},
		{Approval{TokenNonce: "n1", Group: "grp-1"}, "grp-1"},
		{Approval{Group: "grp-1"}, ""},
		{Approval{}, ""},
	} {
		if got := c.a.SelfKey(); got != c.want {
			t.Errorf("%+v: SelfKey %q, want %q", c.a, got, c.want)
		}
	}
}

// #1631: OnBase counts an approval only on the base it was given on; one
// saved before bases were recorded only on the default branch with no base
// change since; anything unknown counts as changed.
func TestOnBase(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	never := func(time.Time) bool { return false }
	always := func(time.Time) bool { return true }
	withBase := Approval{Base: "release", At: at}
	legacy := Approval{At: at}
	cases := []struct {
		name    string
		a       Approval
		base    string
		def     string
		changed func(time.Time) bool
		want    bool
	}{
		{"its base", withBase, "release", "main", always, true},
		{"another base", withBase, "main", "main", never, false},
		{"base unknown", withBase, "", "main", never, false},
		{"old, default branch, no change", legacy, "main", "main", never, true},
		{"old, default branch, changed or unknown", legacy, "main", "main", always, false},
		{"old, another branch", legacy, "release", "main", never, false},
		{"old, default unknown", legacy, "main", "", never, false},
		{"old, no timeline", legacy, "main", "main", nil, false},
		// #1841: Mergepace's clock may be ahead of the code host's, so a
		// change the code host dates up to BaseChangeSkew before the approval ends it.
		{"old, changed just before (clock skew)", legacy, "main", "main", changedAt(at.Add(-BaseChangeSkew + time.Second)), false},
		{"old, changed in the skew's first second", legacy, "main", "main", changedAt(at.Add(-BaseChangeSkew)), false},
		{"old, changed well before", legacy, "main", "main", changedAt(at.Add(-BaseChangeSkew - time.Second)), true},
		{"old, changed after", legacy, "main", "main", changedAt(at.Add(time.Second)), false},
	}
	for _, c := range cases {
		if got := c.a.OnBase(c.base, c.def, c.changed); got != c.want {
			t.Errorf("%s: OnBase = %v, want %v", c.name, got, c.want)
		}
	}
}

// changedAt is a changedSince (OnBase) for one base change at c.
func changedAt(c time.Time) func(time.Time) bool {
	return func(t time.Time) bool { return !c.Before(t) }
}

// #1631: approving the same commit again on another base replaces the
// stale approval instead of being skipped or refused as a clash.
func TestDecideAnotherBase(t *testing.T) {
	t.Parallel()

	old := Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "octo/rev", TokenNonce: "k1", Base: "release"}
	again := old
	again.Base = "main"
	if act, at, _, clash := Decide([]Approval{old}, again); act != Replace || at != 0 || clash {
		t.Fatalf("same name on a new base: %v %d %v, want Replace 0", act, at, clash)
	}
	// Through another key: still no clash with a stale approval.
	other := again
	other.TokenNonce = "k2"
	if act, _, _, clash := Decide([]Approval{old}, other); act != Replace || clash {
		t.Fatalf("another key on a new base: %v %v, want Replace", act, clash)
	}
	// The same base: as before, the same approval or a clash.
	if act, _, _, clash := Decide([]Approval{again}, again); act != Skip || clash {
		t.Fatalf("same base again: %v %v, want Skip", act, clash)
	}
	if act, _, _, clash := Decide([]Approval{again}, other); act != Skip || !clash {
		t.Fatalf("same base through another key: %v %v, want a clash", act, clash)
	}
	// Another start ID on a new base is a row of its own.
	started := again
	started.Agent = "octo/rev-s-1"
	if act, _, _, _ := Decide([]Approval{old}, started); act != Insert {
		t.Fatalf("another start ID on a new base: %v, want Insert", act)
	}

	var s Store
	s.Add(old)
	s.Add(again)
	if got := s.For("acme/app", 7, "abc"); len(got) != 1 || got[0].Base != "main" {
		t.Fatalf("memory: %+v, want one approval on main", got)
	}
}

// #1633: a connector approval saved without its account (MakerID 0) no
// longer counts, so it blocks nothing: the same session approving again
// through the connector, now with its account, replaces it.
func TestDecideOldConnectorApproval(t *testing.T) {
	t.Parallel()

	old := Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "rev/r1", Base: "main"}
	again := old
	again.MakerID = 7
	if act, at, _, clash := Decide([]Approval{old}, again); act != Replace || at != 0 || clash {
		t.Fatalf("re-approval with the account: %v %d %v, want Replace 0", act, at, clash)
	}
	// Another start ID of the same session is a row of its own.
	started := again
	started.Agent = "rev/r1-s-1234567890"
	if act, _, _, clash := Decide([]Approval{old}, started); act != Insert || clash {
		t.Fatalf("another start ID: %v %v, want Insert", act, clash)
	}
	// Once replaced, the same approval again is kept once.
	if act, _, _, clash := Decide([]Approval{again}, again); act != Skip || clash {
		t.Fatalf("the same approval again: %v %v, want Skip", act, clash)
	}
	// The old row again (no account) is kept once, not doubled.
	if act, _, _, clash := Decide([]Approval{old}, old); act != Skip || clash {
		t.Fatalf("the old row again: %v %v, want Skip", act, clash)
	}
}

// #3723: CleanAnswers keeps a list whole or refuses it, saying what to fix.
func TestCleanAnswers(t *testing.T) {
	t.Parallel()
	got, err := CleanAnswers([]Answer{
		{ID: " repo:p1 ", Result: "PASS", Reason: "kept only on a fail"},
		{ID: "org:p1", Result: "fail", Reason: " two\nlines\x00 "},
		{ID: "repo:p1", Result: "fail", Reason: "on second look"},
		{ID: "org:p1", Result: "pass"},
	})
	want := []Answer{{ID: "repo:p1", Result: AnswerFail, Reason: "on second look"}, {ID: "org:p1", Result: AnswerFail, Reason: "two lines"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v %v, want %+v (a fail wins for one id)", got, err, want)
	}
	if got, err := CleanAnswers(nil); got != nil || err != nil {
		t.Fatalf("none: %+v %v", got, err)
	}
	long := make([]Answer, MaxAnswers+1)
	for i := range long {
		long[i] = Answer{ID: "repo:p" + string(rune('a'+i%26)), Result: AnswerPass}
	}
	for name, in := range map[string][]Answer{
		"no id":       {{Result: AnswerPass}},
		"space in id": {{ID: "repo p1", Result: AnswerPass}},
		"long id":     {{ID: "repo:" + strings.Repeat("p", MaxAnswerID), Result: AnswerPass}},
		"result":      {{ID: "repo:p1", Result: "skip"}},
		"no result":   {{ID: "repo:p1"}},
		"long reason": {{ID: "repo:p1", Result: AnswerFail, Reason: strings.Repeat("é", MaxAnswerReason+1)}},
		"too many":    long,
	} {
		var ae *AnswerError
		if got, err := CleanAnswers(in); got != nil || !errors.As(err, &ae) || ae.Msg == "" {
			t.Errorf("%s: %+v %v, want refused", name, got, err)
		}
	}
	// At the limits it is taken.
	if _, err := CleanAnswers([]Answer{{ID: strings.Repeat("p", MaxAnswerID), Result: AnswerFail, Reason: strings.Repeat("é", MaxAnswerReason)}}); err != nil {
		t.Fatal(err)
	}
}

// Approving the same commit again keeps the first approval with its
// answers, in memory and through a backend, and hands it back as earlier.
func TestRecordKeepsFirstAnswers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	first := Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "octo/rev", At: time.Now(), TokenNonce: "k1", Base: "main",
		Principles: []Answer{{ID: "repo:p1", Result: AnswerPass}}}
	again := first
	again.Principles = []Answer{{ID: "repo:p1", Result: AnswerFail, Reason: "changed my mind"}}
	for _, shared := range []bool{false, true} {
		s := &Store{}
		if shared {
			if err := s.UseBackend(ctx, &sharedBE{}); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := s.Record(ctx, first); err != nil {
			t.Fatal(err)
		}
		earlier, clash, err := s.Record(ctx, again)
		if err != nil || clash || !reflect.DeepEqual(earlier.Principles, first.Principles) {
			t.Fatalf("shared %v: earlier %+v clash %v %v", shared, earlier, clash, err)
		}
		if got := s.For("acme/app", 7, "abc"); len(got) != 1 || !reflect.DeepEqual(got[0].Principles, first.Principles) {
			t.Fatalf("shared %v: kept %+v", shared, got)
		}
	}
}
