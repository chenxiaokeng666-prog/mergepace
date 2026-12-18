package route

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

// memHandoffs is HandoffStore in memory, shared by routers as the database
// is by server copies; fail makes every call fail.
type memHandoffs struct {
	mu   sync.Mutex
	rows []Handoff
	fail bool
}

func (m *memHandoffs) SaveHandoff(_ context.Context, _ string, h Handoff, _ time.Duration, _ int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("database down")
	}
	h.Task = strings.ToLower(h.Task)
	m.rows = slices.DeleteFunc(m.rows, func(o Handoff) bool { return o.Task == h.Task })
	m.rows = append(m.rows, h)
	return nil
}

func (m *memHandoffs) Handoffs(context.Context, string, int) ([]Handoff, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return nil, errors.New("database down")
	}
	return slices.Clone(m.rows), nil
}

func (m *memHandoffs) EndHandoff(_ context.Context, _ string, task string, through time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("database down")
	}
	m.rows = slices.DeleteFunc(m.rows, func(h Handoff) bool { return strings.EqualFold(h.Task, task) && !h.SavedAt.After(through) })
	return nil
}

func (m *memHandoffs) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rows)
}

// handoffFake has #11 (web/src/settings/**, web/src/i18n/en.ts) and #9,
// which needs web/src/i18n/en.ts too, and no open pull request.
func handoffFake() *fake {
	return &fake{issues: []github.Issue{
		{Number: 11, Title: "New settings screen", Body: "Paths:\n- web/src/settings/**\n- `web/src/i18n/en.ts`\n"},
		{Number: 9, Title: "Translate", Body: "Paths: web/src/i18n/en.ts"},
	}}
}

const handoffBranch = "feat/11-new-settings-screen"

// handoffRouter is a router on f with hand-offs kept in h, where octo/b1
// claimed #11, pushed handoffBranch and gave the claim back with it; the
// clock is past the release's grace.
func handoffRouter(t *testing.T, f *fake, h *memHandoffs, at *time.Time) *Router {
	t.Helper()
	ctx := WithHolder(context.Background(), "account:1")
	r := newRouter(t, f)
	r.Handoffs = h
	r.Now = func() time.Time { return *at }
	got, err := r.Claim(ctx, "acme/app", "octo/b1", "#11", []string{"web/src/settings/**", "web/src/i18n/en.ts"})
	if err != nil || got.Status != Assigned {
		t.Fatalf("claim: %+v %v", got, err)
	}
	if err := r.SaveHandoff(ctx, *got.Lease, handoffBranch, "the code host refused the pull request"); err != nil {
		t.Fatal(err)
	}
	if err := r.Leases.Release(got.Lease.ID); err != nil {
		t.Fatal(err)
	}
	*at = at.Add(5 * time.Minute)
	r.Invalidate("acme/app")
	return r
}

// A pushed branch given back with release_claim (#6256) keeps its claim's
// files held for other tasks, on any copy and after a restart (a new
// router on the same rows), and its task goes out only to continue it:
// the hand-out carries continue_branch.
func TestHandoffHoldsFilesAndContinues(t *testing.T) {
	t.Parallel()
	at := now
	h := &memHandoffs{}
	f := handoffFake()
	r := handoffRouter(t, f, h, &at)
	if h.count() != 1 || h.rows[0].Branch != handoffBranch || h.rows[0].Task != "#11" ||
		!slices.Equal(h.rows[0].Paths, []string{"web/src/settings/**", "web/src/i18n/en.ts"}) || h.rows[0].Agent != "octo/b1" {
		t.Fatalf("saved %+v", h.rows)
	}
	// Another task needing one of its files is refused it.
	ctx := WithHolder(context.Background(), "account:2")
	got, err := r.Claim(ctx, "acme/app", "octo/b2", "#9", []string{"web/src/i18n/en.ts"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != Conflict || len(got.Skipped) != 1 || !strings.Contains(got.Skipped[0].With, "pushed branch "+handoffBranch+" of #11") {
		t.Fatalf("claim of #9: %+v, want a conflict with #11's pushed branch", got)
	}
	// A restart (a new router on the same rows): next_task skips #9 and
	// hands #11 out to continue the branch.
	r2 := newRouter(t, f)
	r2.Handoffs = h
	r2.Now = func() time.Time { return at }
	got = next(t, r2, "octo/b3")
	if got.Status != Assigned || got.Task.Ref != "#11" || got.ContinueBranch != handoffBranch {
		t.Fatalf("next: %+v, want #11 continuing %s", got, handoffBranch)
	}
	if s := skipOf(got, "#9"); s == nil || s.Kind != SkipFiles {
		t.Fatalf("next skipped %+v, want #9 held for #11's files", got.Skipped)
	}
	// Renewed, the claim still says which branch it continues.
	again := next(t, r2, "octo/b3")
	if again.Status != Assigned || again.ContinueBranch != handoffBranch {
		t.Fatalf("renewed: %+v", again)
	}
	// claim_task on it says so too.
	r3 := handoffRouter(t, handoffFake(), &memHandoffs{}, &at)
	got, err = r3.Claim(ctx, "acme/app", "octo/b2", "#11", []string{"web/src/settings/**"})
	if err != nil || got.Status != Assigned || got.ContinueBranch != handoffBranch {
		t.Fatalf("claim of #11: %+v %v, want it continuing %s", got, err, handoffBranch)
	}
	// A task with no hand-off carries none.
	r4 := newRouter(t, handoffFake())
	r4.Handoffs = &memHandoffs{}
	if got := next(t, r4, "octo/b1"); got.Status != Assigned || got.ContinueBranch != "" {
		t.Fatalf("next with no hand-off: %+v", got)
	}
}

// The hand-off ends when a pull request opens from its branch (the open
// pull requests' list, as read on the pull request event) or when the
// task's issue is closed: its files are free again and the row is gone. A
// fork's pull request on a branch of the same name ends nothing.
func TestHandoffEndsWithPullRequestOrClosedIssue(t *testing.T) {
	t.Parallel()
	ctx := WithHolder(context.Background(), "account:2")
	claim9 := func(r *Router) Result {
		t.Helper()
		got, err := r.Claim(ctx, "acme/app", "octo/b2", "#9", []string{"web/src/i18n/en.ts"})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// A fork's pull request from a branch of that name: still held.
	at := now
	h := &memHandoffs{}
	f := handoffFake()
	r := handoffRouter(t, f, h, &at)
	fork := github.PullRequest{Number: 20}
	fork.Head.Ref, fork.User.Login = handoffBranch, "stranger"
	fork.Head.Repo, fork.Base.Repo = &github.Repo{FullName: "stranger/app"}, &github.Repo{FullName: "acme/app"}
	f.open, f.files = []github.PullRequest{fork}, map[int][]string{20: {"README.md"}}
	r.Invalidate("acme/app")
	if got := claim9(r); got.Status != Conflict || h.count() != 1 {
		t.Fatalf("after a fork's pull request: %+v, rows %+v", got, h.rows)
	}

	// The pull request opens from the branch: ended, #9 is free.
	f.open = []github.PullRequest{samePull(21, handoffBranch, "octo")}
	f.files = map[int][]string{21: {"web/src/settings/page.ts"}}
	r.Invalidate("acme/app")
	if got := claim9(r); got.Status != Assigned || h.count() != 0 {
		t.Fatalf("after the pull request opened: %+v, rows %+v", got, h.rows)
	}

	// The issue is closed: ended too.
	at = now
	h = &memHandoffs{}
	f = handoffFake()
	r = handoffRouter(t, f, h, &at)
	f.issues = without(f.issues, 11)
	r.Invalidate("acme/app")
	if got := claim9(r); got.Status != Assigned || h.count() != 0 {
		t.Fatalf("after the issue closed: %+v, rows %+v", got, h.rows)
	}
}

// Without a store, SaveHandoff refuses (the claim is kept by the caller),
// and a store that fails saves nothing.
func TestSaveHandoffRefusedWithoutStore(t *testing.T) {
	t.Parallel()
	r := newRouter(t, handoffFake())
	ctx := WithHolder(context.Background(), "account:1")
	got, err := r.Claim(ctx, "acme/app", "octo/b1", "#11", []string{"web/src/settings/**"})
	if err != nil || got.Status != Assigned {
		t.Fatalf("claim: %+v %v", got, err)
	}
	if err := r.SaveHandoff(ctx, *got.Lease, handoffBranch, ""); !errors.Is(err, ErrNoHandoffs) {
		t.Fatalf("save without a store: %v", err)
	}
	r.Handoffs = &memHandoffs{fail: true}
	if err := r.SaveHandoff(ctx, *got.Lease, handoffBranch, ""); err == nil {
		t.Fatal("a failing store saved")
	}
}

// A claim given back with its pushed branch was handed in: it isn't
// counted as given back with no pull request, so two hand-offs never set
// the task aside.
func TestHandoffIsNotAGiveBack(t *testing.T) {
	t.Parallel()
	at := now
	g := &giveBacksFake{}
	f := handoffFake()
	r := newRouter(t, f)
	r.Handoffs = &memHandoffs{}
	r.Now = func() time.Time { return at }
	r.GiveBacks = g
	r.Leases.GaveBack = r.NoteGiveBack
	ctx := WithHolder(context.Background(), "account:1")
	for i, agent := range []string{"octo/b1", "octo/b2"} {
		got, err := r.Claim(ctx, "acme/app", agent, "#11", []string{"web/src/settings/**"})
		if err != nil || got.Status != Assigned {
			t.Fatalf("claim %d: %+v %v", i, got, err)
		}
		if err := r.SaveHandoff(ctx, *got.Lease, handoffBranch, ""); err != nil {
			t.Fatal(err)
		}
		if err := r.Leases.Release(got.Lease.ID); err != nil {
			t.Fatal(err)
		}
		at = at.Add(5 * time.Minute)
		r.Invalidate("acme/app")
	}
	if n := g.count("#11"); n != 0 {
		t.Fatalf("%d give-backs counted for hand-offs, want none", n)
	}
	// One given back without a branch still counts.
	r2 := newRouter(t, handoffFake())
	r2.Handoffs = &memHandoffs{}
	r2.Now = func() time.Time { return at }
	r2.GiveBacks = g
	r2.Leases.GaveBack = r2.NoteGiveBack
	got, err := r2.Claim(ctx, "acme/app", "octo/b3", "#9", []string{"web/src/i18n/en.ts"})
	if err != nil || got.Status != Assigned {
		t.Fatalf("claim of #9: %+v %v", got, err)
	}
	if err := r2.Leases.Release(got.Lease.ID); err != nil {
		t.Fatal(err)
	}
	if n := g.count("#9"); n != 1 {
		t.Fatalf("%d give-backs counted for #9, want 1", n)
	}
}
