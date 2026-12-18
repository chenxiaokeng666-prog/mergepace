package lease

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestReleaseTask(t *testing.T) {
	s, _ := Open("")
	now := time.Now()
	s.Grant("acme/app", "a1", "#5", nil, time.Hour, now)
	s.Grant("acme/app", "a2", "#6", nil, time.Hour, now)
	s.Grant("other/x", "a3", "#5", nil, time.Hour, now)
	if n, err := s.ReleaseTask("Acme/App", "#5"); n != 1 || err != nil {
		t.Fatalf("released %d (%v), want 1", n, err)
	}
	if got := len(s.AllActive(now)); got != 2 {
		t.Fatalf("%d leases left, want 2", got)
	}
}

// ReleaseQuiet ends a claim only while its agent stays silent, and reports
// the kind it is given.
func TestReleaseQuiet(t *testing.T) {
	s, _ := Open("")
	var kinds []string
	s.OnEvent = func(kind string, _ Lease) { kinds = append(kinds, kind) }
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	l, err := s.Grant("o/r", "b-s-7f3c01a9", "#1", []string{"a.go"}, 2*time.Hour, t0)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ReleaseQuiet(l.ID, t0.Add(-time.Second), "start_silent"); ok || err != nil {
		t.Fatalf("heard from after the cut-off: released %v %v", ok, err)
	}
	if ok, err := s.ReleaseQuiet(l.ID, t0, "start_silent"); !ok || err != nil {
		t.Fatalf("silent since the cut-off: released %v %v", ok, err)
	}
	if ok, _ := s.ReleaseQuiet(l.ID, t0, "start_silent"); ok {
		t.Fatal("released twice")
	}
	if len(kinds) != 2 || kinds[1] != "start_silent" {
		t.Fatalf("events %v, want granted then start_silent", kinds)
	}
}

// A claim given back leaves a mark on its task for ReleasedFor that every
// copy reads (ReadReleased), one per task, and that is never a claim: no
// read, change, lookup or expiry sees it.
func TestReleaseLeavesAMark(t *testing.T) {
	t.Parallel()
	s, _ := Open("")
	t0 := time.Date(2026, 11, 15, 1, 0, 0, 0, time.UTC)
	clock := t0
	s.Now = func() time.Time { return clock }
	var events []string
	s.OnEvent = func(kind string, l Lease) { events = append(events, kind+" "+l.Task) }
	a, _ := s.GrantBy("acme/app", "octo/builder-1", "token:A", "#12", []string{"docs/a.md"}, time.Hour, t0)
	if err := s.Release(a.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ReadActive("acme/app", t0); len(got) != 0 {
		t.Fatalf("active after release: %+v", got)
	}
	got, err := s.ReadReleased("acme/app", t0)
	want := []Released{{Task: "#12", Agent: "octo/builder-1", Holder: "token:A", At: t0}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("released = %+v, %v; want %+v", got, err, want)
	}
	// Given back again a minute later: still one mark, the newest.
	clock = t0.Add(time.Minute)
	b, _ := s.GrantBy("acme/app", "octo/builder-2", "token:B", "#12", nil, time.Hour, clock)
	if err := s.Release(b.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ReadReleased("acme/app", clock)
	if len(got) != 1 || got[0].Agent != "octo/builder-2" || !got[0].At.Equal(clock) {
		t.Fatalf("released = %+v; want builder-2's only", got)
	}
	if n := len(s.mem.leases); n != 1 {
		t.Fatalf("%d entries kept; want the one mark", n)
	}
	// A mark is no claim: a grant on its files isn't refused, and releasing
	// or looking up the task's claims doesn't see it.
	if _, err := s.GrantChecked("acme/app", "octo/builder-3", "", "#13", []string{"docs/a.md"}, time.Hour, clock, func(active []Lease) error {
		if len(active) != 0 {
			return errors.New("mark seen as a claim")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.ReleaseTask("acme/app", "#12"); n != 0 {
		t.Fatalf("ReleaseTask ended %d claims; want 0", n)
	}
	// It ends by itself, with no event.
	events = nil
	end := clock.Add(ReleasedFor)
	s.Expire(end)
	if got, _ := s.ReadReleased("acme/app", end); len(got) != 0 {
		t.Fatalf("released after %v: %+v", ReleasedFor, got)
	}
	if len(events) != 0 {
		t.Fatalf("events = %v; want none for a mark", events)
	}
}

// A claim ended for a reason its agent should hear (#2752) leaves an end
// record by its ID, with the reason, that lasts a little past the claim's
// own end: a task closed or finished (ReleaseTaskAs), a reason the caller
// names (ReleaseTaskEnded), another session taking it over. A claim given
// back by its agent, or taken again by the same agent, leaves none, and a
// record is never a claim.
func TestEndRecords(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	s, _ := Open("")
	s.Now = func() time.Time { return now }
	grant := grantTask(t, s, now)
	closed, merged, given, taken, self := grant("octo/a", "#1"), grant("octo/b", "feat/2"), grant("octo/c", "#3"), grant("octo/d", "#4"), grant("octo/e", "#5")
	if _, err := s.ReleaseTaskAs("acme/app", "#1", "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReleaseTaskEnded("acme/app", "feat/2", "done", EndPRMerged); err != nil {
		t.Fatal(err)
	}
	if err := s.Release(given.ID); err != nil {
		t.Fatal(err)
	}
	later := now.Add(30 * time.Minute)
	if _, err := s.TakeOverBy([]string{taken.ID}, "acme/app", "octo/d2", "token:k", "#4", []string{"#4.go"}, time.Hour, time.Minute, later); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeOverBy([]string{self.ID}, "acme/app", "octo/e", "token:k", "#5", []string{"#5.go"}, time.Hour, time.Minute, later); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		l    Lease
		want string
	}{{closed, EndTaskClosed}, {merged, EndPRMerged}, {taken, EndTakenOver}, {given, ""}, {self, ""}} {
		e, ok, err := s.Ended(c.l.ID, later)
		if err != nil {
			t.Fatal(err)
		}
		if c.want == "" {
			if ok {
				t.Errorf("%s: an end record %+v, want none", c.l.Task, e)
			}
			continue
		}
		if !ok || e.Reason != c.want || e.Agent != c.l.Agent || e.Task != c.l.Task || e.Holder != "token:k" || e.Repo != "acme/app" {
			t.Errorf("%s: %+v (ok %v), want reason %s for %s", c.l.Task, e, ok, c.want, c.l.Agent)
		}
		// It lasts as long as the claim could still be renewed, and a
		// little longer; then it's gone.
		if !e.Expires.Equal(c.l.Expires.Add(EndedFor)) {
			t.Errorf("%s: lasts until %v, want %v", c.l.Task, e.Expires, c.l.Expires.Add(EndedFor))
		}
		if _, ok, _ := s.Ended(c.l.ID, e.Expires); ok {
			t.Errorf("%s: still read at its end", c.l.Task)
		}
	}
	ends, err := s.ReadEnds("ACME/app", later)
	if err != nil || len(ends) != 3 || ends[2].Task != "#4" {
		t.Fatalf("ends: %+v %v", ends, err)
	}
	// Records are no claims: only the two taken-over claims are active, and
	// an ended claim can't be found, renewed or released.
	if active := s.Active("acme/app", later); len(active) != 2 {
		t.Errorf("active: %+v, want the 2 new claims", active)
	}
	if _, ok := s.Get(closed.ID, later); ok {
		t.Error("an ended claim is found")
	}
	if _, err := s.RenewBy(closed.ID, "token:k", time.Hour, later); !errors.Is(err, ErrNotFound) {
		t.Errorf("renewing an ended claim: %v, want ErrNotFound", err)
	}
	// A claim marked (MarkEnded) keeps its files and gets a record.
	marked := grant("octo/f", "feat/6")
	if n, err := s.MarkEnded("acme/app", "feat/6", EndPRClosed); err != nil || n != 1 {
		t.Fatalf("mark: %d %v", n, err)
	}
	if _, ok := s.Get(marked.ID, later); !ok {
		t.Error("a marked claim ended")
	}
	if e, ok, _ := s.Ended(marked.ID, later); !ok || e.Reason != EndPRClosed {
		t.Errorf("marked: %+v %v, want %s", e, ok, EndPRClosed)
	}
	// Expire drops the records that ran out with the claims.
	s.Expire(now.Add(3 * time.Hour))
	if ends, _ := s.ReadEnds("acme/app", now); len(ends) != 0 {
		t.Errorf("after expiry: %+v", ends)
	}
}

// A backend that keeps no end records (not an Ender) answers none, and its
// claims still end.
func TestEndRecordsWithoutEnder(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	s, _ := Open("")
	s.Now = func() time.Time { return now }
	if err := s.UseBackend(plainBackend{&memory{leases: map[string]Lease{}}}, now); err != nil {
		t.Fatal(err)
	}
	l, err := s.Grant("acme/app", "octo/a", "#1", nil, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.ReleaseTaskAs("acme/app", "#1", "done"); err != nil || n != 1 {
		t.Fatalf("release: %d %v", n, err)
	}
	if e, ok, err := s.Ended(l.ID, now); err != nil || ok {
		t.Errorf("ended: %+v %v %v, want none", e, ok, err)
	}
	if ends, err := s.ReadEnds("acme/app", now); err != nil || len(ends) != 0 {
		t.Errorf("ends: %+v %v, want none", ends, err)
	}
}

// plainBackend is the memory backend without its end records.
type plainBackend struct{ m *memory }

func (b plainBackend) Change(ctx context.Context, repo string, fn func([]Lease) (Changes, error)) error {
	return b.m.Change(ctx, repo, func(list []Lease) (Changes, error) {
		ch, err := fn(list)
		ch.End = nil
		return ch, err
	})
}

func (b plainBackend) Active(ctx context.Context, repo string, now time.Time) ([]Lease, error) {
	return b.m.Active(ctx, repo, now)
}

func (b plainBackend) Get(ctx context.Context, id string) (Lease, bool, error) {
	return b.m.Get(ctx, id)
}

func (b plainBackend) Expire(ctx context.Context, now time.Time) ([]Lease, error) {
	return b.m.Expire(ctx, now)
}

// DropEnded takes back the pr_closed marks of a task's active claims, so
// their agents work on (#3657): the record is gone at once. A claim on
// another task, a record with another reason, and a claim that ended keep
// theirs; and while the records can't be read, nothing is taken back.
func TestDropEnded(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	clock := now
	s, _ := Open("")
	s.Now = func() time.Time { return clock }
	grant := grantTask(t, s, clock)
	reopened, other, closedTask := grant("octo/a", "feat/6"), grant("octo/b", "feat/7"), grant("octo/c", "#8")
	for _, task := range []string{"feat/6", "feat/7"} {
		if _, err := s.MarkEnded("acme/app", task, EndPRClosed); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ReleaseTaskAs("acme/app", "#8", "done"); err != nil {
		t.Fatal(err)
	}
	clock = now.Add(10 * time.Minute)
	// Another reason, or no record at all: nothing to drop.
	if n, err := s.DropEnded("acme/app", "#8", EndPRClosed); err != nil || n != 0 {
		t.Fatalf("another reason: %d %v", n, err)
	}
	if n, err := s.DropEnded("ACME/app", "feat/6", EndPRClosed); err != nil || n != 1 {
		t.Fatalf("drop: %d %v, want 1", n, err)
	}
	if e, ok, err := s.Ended(reopened.ID, clock); err != nil || ok {
		t.Errorf("the reopened claim still has %+v (%v)", e, err)
	}
	if ends, err := s.ReadEnds("acme/app", clock); err != nil || len(ends) != 2 {
		t.Errorf("ends after the drop: %+v %v, want feat/7's and #8's", ends, err)
	}
	if _, ok := s.Get(reopened.ID, clock); !ok {
		t.Error("dropping the record ended the claim")
	}
	if e, ok, _ := s.Ended(other.ID, clock); !ok || e.Reason != EndPRClosed {
		t.Errorf("another branch's claim: %+v %v, want still %s", e, ok, EndPRClosed)
	}
	if e, ok, _ := s.Ended(closedTask.ID, clock); !ok || e.Reason != EndTaskClosed {
		t.Errorf("a closed task's claim: %+v %v, want still %s", e, ok, EndTaskClosed)
	}
	// Closed again, it is marked again.
	if n, err := s.MarkEnded("acme/app", "feat/6", EndPRClosed); err != nil || n != 1 {
		t.Fatalf("mark again: %d %v", n, err)
	}
	if e, ok, _ := s.Ended(reopened.ID, clock); !ok || e.Reason != EndPRClosed {
		t.Errorf("closed again: %+v %v, want %s", e, ok, EndPRClosed)
	}

	// Records that can't be read: an error, and the mark stays.
	down := &endsDown{&memory{leases: map[string]Lease{}}}
	s2, _ := Open("")
	s2.Now = func() time.Time { return now }
	if err := s2.UseBackend(down, now); err != nil {
		t.Fatal(err)
	}
	l, err := s2.Grant("acme/app", "octo/a", "feat/6", nil, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s2.MarkEnded("acme/app", "feat/6", EndPRClosed); err != nil {
		t.Fatal(err)
	}
	if n, err := s2.DropEnded("acme/app", "feat/6", EndPRClosed); !errors.Is(err, ErrUnread) || n != 0 {
		t.Fatalf("records down: %d %v, want ErrUnread", n, err)
	}
	if e, ok, _ := s2.Ended(l.ID, now); !ok || e.Reason != EndPRClosed {
		t.Errorf("records down: %+v %v, want the mark kept", e, ok)
	}
}

// endsDown is the memory backend whose end records can't be listed.
type endsDown struct{ *memory }

func (endsDown) Ends(context.Context, string, time.Time) ([]End, error) {
	return nil, errors.New("database down")
}

// afterEnds is the memory backend that runs hook right after its end
// records are listed, so a test can land a change between DropEnded's read
// and its write.
type afterEnds struct {
	*memory
	hook func()
}

func (b *afterEnds) Ends(ctx context.Context, repo string, now time.Time) ([]End, error) {
	ends, err := b.memory.Ends(ctx, repo, now)
	if b.hook != nil {
		h := b.hook
		b.hook = nil
		h()
	}
	return ends, err
}

// A pull request closed again between DropEnded's read and its write keeps
// the new pr_closed mark (#3678): only the record that was read is dropped.
func TestDropEndedKeepsMarkWrittenAfterRead(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	clock := now
	b := &afterEnds{memory: &memory{leases: map[string]Lease{}}}
	s, _ := Open("")
	s.Now = func() time.Time { return clock }
	if err := s.UseBackend(b, now); err != nil {
		t.Fatal(err)
	}
	l, err := s.Grant("acme/app", "octo/a", "feat/6", nil, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkEnded("acme/app", "feat/6", EndPRClosed); err != nil {
		t.Fatal(err)
	}
	clock = now.Add(time.Minute)
	b.hook = func() {
		clock = now.Add(2 * time.Minute)
		if n, err := s.MarkEnded("acme/app", "feat/6", EndPRClosed); err != nil || n != 1 {
			t.Errorf("second close: %d %v", n, err)
		}
	}
	if _, err := s.DropEnded("acme/app", "feat/6", EndPRClosed); err != nil {
		t.Fatal(err)
	}
	if e, ok, _ := s.Ended(l.ID, clock); !ok || e.Reason != EndPRClosed || !e.At.Equal(now.Add(2*time.Minute)) {
		t.Fatalf("after the interleaved close: %+v %v, want the second mark kept", e, ok)
	}
	// With nothing in between, the mark is dropped.
	if n, err := s.DropEnded("acme/app", "feat/6", EndPRClosed); err != nil || n != 1 {
		t.Fatalf("single reopen: %d %v, want 1", n, err)
	}
	if _, ok, _ := s.Ended(l.ID, clock); ok {
		t.Error("the single reopen kept the mark")
	}
}

// GaveBack hears each claim given back with its task and when (#5114), and
// not a claim ended another way (ReleaseQuiet) or a refused release.
func TestReleaseGaveBack(t *testing.T) {
	t.Parallel()
	s, _ := Open("")
	t0 := time.Date(2026, 11, 28, 18, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return t0 }
	var heard []string
	s.GaveBack = func(repo, task string, at time.Time) {
		heard = append(heard, repo+" "+task+" "+at.Format(time.RFC3339))
	}
	a, _ := s.GrantBy("acme/app", "octo/builder-1", "", "#12", []string{"a.go"}, time.Hour, t0)
	if err := s.Release(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Release("no-such-claim"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown claim: %v", err)
	}
	b, _ := s.GrantBy("acme/app", "octo/builder-2", "", "#13", []string{"b.go"}, time.Hour, t0)
	if _, err := s.ReleaseQuiet(b.ID, t0.Add(time.Hour), "start_silent"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"acme/app #12 2026-11-28T18:00:00Z"}; !reflect.DeepEqual(heard, want) {
		t.Fatalf("heard %v, want %v", heard, want)
	}
}
