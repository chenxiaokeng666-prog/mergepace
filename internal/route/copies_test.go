package route

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/lease"
)

// sharedClaims is a lease.Backend standing for the database several server
// copies share. before, when set, runs once at the start of the next change,
// as another copy's grant landing between this copy's read and its write.
type sharedClaims struct {
	mu     sync.Mutex
	leases map[string]lease.Lease
	before func(put func(lease.Lease))
}

func newSharedClaims() *sharedClaims { return &sharedClaims{leases: map[string]lease.Lease{}} }

func (b *sharedClaims) Change(_ context.Context, repo string, fn func([]lease.Lease) (lease.Changes, error)) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if before := b.before; before != nil {
		b.before = nil
		before(func(l lease.Lease) { b.leases[l.ID] = l })
	}
	var list []lease.Lease
	for _, l := range b.leases {
		if strings.EqualFold(l.Repo, repo) {
			list = append(list, l)
		}
	}
	ch, err := fn(list)
	if err != nil {
		return err
	}
	for _, id := range ch.Delete {
		delete(b.leases, id)
	}
	for _, l := range ch.Put {
		b.leases[l.ID] = l
	}
	return nil
}

func (b *sharedClaims) Active(_ context.Context, repo string, now time.Time) ([]lease.Lease, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []lease.Lease
	for _, l := range b.leases {
		if (repo == "" || strings.EqualFold(l.Repo, repo)) && l.Expires.After(now) {
			out = append(out, l)
		}
	}
	return out, nil
}

func (b *sharedClaims) Get(_ context.Context, id string) (lease.Lease, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	l, ok := b.leases[id]
	return l, ok, nil
}

func (b *sharedClaims) Expire(context.Context, time.Time) ([]lease.Lease, error) { return nil, nil }

// copyOn is a router standing for one server copy, its claims on b.
func copyOn(t *testing.T, f *fake, b lease.Backend) *Router {
	t.Helper()
	r := newRouter(t, f)
	if err := r.Leases.UseBackend(b, now); err != nil {
		t.Fatal(err)
	}
	return r
}

func otherCopysClaim(agent, task string, paths ...string) lease.Lease {
	return lease.Lease{ID: "other-" + agent, Repo: "acme/app", Agent: agent, Task: task, Paths: paths, Granted: now, Expires: now.Add(time.Hour), LastSeen: now}
}

// Another copy grants the task this copy picked after this copy read the
// claims: the grant is refused inside its change and the next free task
// goes out instead.
func TestNextSkipsATaskAnotherCopyJustGranted(t *testing.T) {
	b := newSharedClaims()
	r := copyOn(t, baseFake(), b)
	b.before = func(put func(lease.Lease)) { put(otherCopysClaim("octo/builder-9", "#11")) }
	res := next(t, r, "builder-1")
	if res.Status != Assigned || res.Task.Ref != "#12" {
		t.Fatalf("got %s %+v, want #12 (#11 went to the other copy's agent)", res.Status, res.Task)
	}
	if n := len(r.Leases.Active("acme/app", now)); n != 2 {
		t.Fatalf("%d claims, want 2", n)
	}
}

// The same when another copy's agent took the task's files.
func TestNextSkipsFilesAnotherCopyJustClaimed(t *testing.T) {
	b := newSharedClaims()
	r := copyOn(t, baseFake(), b)
	b.before = func(put func(lease.Lease)) { put(otherCopysClaim("octo/builder-9", "fix-i18n", "web/src/i18n/**")) }
	res := next(t, r, "builder-1")
	if res.Status != Assigned || res.Task.Ref != "#12" {
		t.Fatalf("got %s %+v, want #12 (#11's files are taken)", res.Status, res.Task)
	}
	var found bool
	for _, s := range res.Skipped {
		if s.Task == "#11" && s.Kind == SkipFiles && s.With == "octo/builder-9 on fix-i18n" {
			found = true
		}
	}
	if !found {
		t.Fatalf("skipped = %+v, want #11 for the other copy's files", res.Skipped)
	}
}

// claim_task on a task another copy just granted is a conflict, not a
// second claim.
func TestClaimRefusedWhenAnotherCopyJustGranted(t *testing.T) {
	b := newSharedClaims()
	r := copyOn(t, baseFake(), b)
	b.before = func(put func(lease.Lease)) { put(otherCopysClaim("rival/builder-9", "#12", "docs/**")) }
	res, err := r.Claim(context.Background(), "acme/app", "octo/builder-1", "#12", []string{"docs/x.md"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Conflict || res.Lease != nil {
		t.Fatalf("got %s %+v, want a conflict", res.Status, res.Lease)
	}
	if n := len(r.Leases.Active("acme/app", now)); n != 1 {
		t.Fatalf("%d claims, want only the other copy's", n)
	}
}

// Two copies with their own locks over one shared backend: agents asking at
// once on different copies get different tasks.
func TestCopiesHandOutDifferentTasks(t *testing.T) {
	b := newSharedClaims()
	f := baseFake()
	copies := []*Router{copyOn(t, f, b), copyOn(t, f, b)}
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := map[string]string{}
	for i, agent := range []string{"builder-1", "builder-2", "builder-3", "builder-4"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := copies[i%2].Next(context.Background(), "acme/app", agent)
			if err != nil {
				t.Error(err)
				return
			}
			if res.Status == Assigned {
				mu.Lock()
				got[agent] = res.Task.Ref
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, ref := range got {
		if seen[ref] {
			t.Fatalf("%s handed out twice: %v", ref, got)
		}
		seen[ref] = true
	}
	// #10 clashes with PR #7, so two tasks go out: #11 and #12.
	if len(got) != 2 {
		t.Fatalf("handed out %v, want #11 and #12 to two agents", got)
	}
}

// unreadable is a shared backend whose reads (Active, Get) fail while fail
// is set, as a database that times out; changes still work.
type unreadable struct {
	*sharedClaims
	fail bool
}

var errDown = errors.New("database timeout")

func (b *unreadable) Active(ctx context.Context, repo string, now time.Time) ([]lease.Lease, error) {
	if b.fail {
		return nil, errDown
	}
	return b.sharedClaims.Active(ctx, repo, now)
}

func (b *unreadable) Get(ctx context.Context, id string) (lease.Lease, bool, error) {
	if b.fail {
		return lease.Lease{}, false, errDown
	}
	return b.sharedClaims.Get(ctx, id)
}

// Claims that can't be read are never taken as "no claims" (fail closed):
// next_task and claim_task hand out nothing, Status and Queue answer an
// error rather than 0 agents, and renewing or releasing doesn't say the
// claim is gone.
func TestUnreadableClaimsFailClosed(t *testing.T) {
	b := &unreadable{sharedClaims: newSharedClaims()}
	r := copyOn(t, baseFake(), b)
	held := next(t, r, "builder-1")
	if held.Status != Assigned || held.Lease == nil {
		t.Fatalf("got %s, want a task while the claims can be read", held.Status)
	}
	b.fail = true
	ctx := context.Background()

	if res, err := r.Next(ctx, "acme/app", "builder-1"); !errors.Is(err, lease.ErrUnread) {
		t.Errorf("next_task for the holder: got %s %v, want ErrUnread", res.Status, err)
	}
	if res, err := r.Next(ctx, "acme/app", "builder-2"); !errors.Is(err, lease.ErrUnread) {
		t.Errorf("next_task for another agent: got %s %v, want ErrUnread", res.Status, err)
	}
	if res, err := r.Claim(ctx, "acme/app", "builder-1", "#12", []string{"docs/x.md"}); !errors.Is(err, lease.ErrUnread) {
		t.Errorf("claim_task: got %s %v, want ErrUnread", res.Status, err)
	}
	if st, err := r.Status(ctx, "acme/app"); !errors.Is(err, lease.ErrUnread) {
		t.Errorf("Status: got %d agents %v, want ErrUnread", st.Agents, err)
	}
	if _, err := r.Queue(ctx, "acme/app"); !errors.Is(err, lease.ErrUnread) {
		t.Errorf("Queue: got %v, want ErrUnread", err)
	}
	if _, err := r.Leases.RenewBy(held.Lease.ID, "", time.Hour, now); !errors.Is(err, lease.ErrUnread) || errors.Is(err, lease.ErrNotFound) {
		t.Errorf("renew: got %v, want ErrUnread, not ErrNotFound", err)
	}
	if err := r.Leases.Release(held.Lease.ID); !errors.Is(err, lease.ErrUnread) {
		t.Errorf("release: got %v, want ErrUnread", err)
	}
	if _, ok, err := r.Leases.Lookup(held.Lease.ID, now); ok || !errors.Is(err, lease.ErrUnread) {
		t.Errorf("Lookup: got %v %v, want ErrUnread", ok, err)
	}
	if _, err := r.Leases.Seen("acme/app", "builder-1", "", time.Hour, now.Add(time.Hour/2)); !errors.Is(err, lease.ErrUnread) {
		t.Errorf("Seen: got %v, want ErrUnread", err)
	}

	b.fail = false
	if n := len(b.leases); n != 1 {
		t.Fatalf("%d claims saved, want only builder-1's first one", n)
	}
	again := next(t, r, "builder-1")
	if again.Lease == nil || again.Lease.ID != held.Lease.ID {
		t.Fatalf("got %+v, want builder-1's claim on %s renewed once the claims can be read", again.Lease, held.Task.Ref)
	}
}
