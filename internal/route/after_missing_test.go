package route

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestExactlyMaxAfterRefsIsHandedOutWhenAllClosed(t *testing.T) {
	t.Parallel()
	sf := &stateFake{fake: orderFake(afterLineOf(MaxAfter)), states: map[int]string{}}
	for i := 101; i <= 100+MaxAfter; i++ {
		sf.states[i] = "closed"
	}
	r := newRouter(t, sf.fake)
	r.Src = sf
	if res := next(t, r, "builder-1"); res.Task == nil || res.Task.Ref != "#20" {
		t.Fatalf("got %+v, want #20", res)
	}
}

func TestClaimOfACachedTaskCarriesItsText(t *testing.T) {
	t.Parallel()
	f := orderFake("")
	f.issues[0].HTMLURL = "https://example.test/acme/app/issues/20"
	r := newRouter(t, f)
	ctx := context.Background()
	if _, err := r.Queue(ctx, "acme/app"); err != nil { // fills the task cache
		t.Fatal(err)
	}
	res, err := r.Claim(ctx, "acme/app", "builder-1", "#20", []string{"b/**"})
	if err != nil || res.Task == nil {
		t.Fatalf("claim = %+v, %v", res, err)
	}
	if res.Task.Title != "Second step" || res.Task.URL != f.issues[0].HTMLURL || res.Task.SourceName != "github" {
		t.Fatalf("task = %+v", res.Task)
	}
	// Claiming again renews, with the same text.
	res, err = r.Claim(ctx, "acme/app", "builder-1", "#20", []string{"b/**"})
	if err != nil || res.Task == nil || res.Task.Title != "Second step" {
		t.Fatalf("renewal = %+v, %v", res, err)
	}
	// A ref that isn't cached still works, without the text.
	res, err = r.Claim(ctx, "acme/app", "builder-2", "#999", []string{"z/**"})
	if err != nil || res.Task == nil || res.Task.Ref != "#999" || res.Task.Title != "" {
		t.Fatalf("uncached claim = %+v, %v", res, err)
	}
}

// A new server copy (or the same one after a restart) reads each closed
// prerequisite again without the database: the 71 issue reads after a
// deploy (#3696). With it, the first copy reads each closed ref once and a
// second copy on the same database reads none of them within closedFor;
// open refs are never saved, so they are read again.
func TestClosedPrerequisitesAreKeptAcrossARestart(t *testing.T) {
	t.Parallel()
	sf := &stateFake{fake: orderFake("After: #31, #32, #33"), states: map[int]string{31: "closed", 32: "closed", 33: "open"}}
	clock := now
	// Without the database: each copy reads every ref again.
	for i := 0; i < 2; i++ {
		before := sf.reads
		if w := waitsOf(t, closedCopy(t, sf, nil, &clock)); w[20] != "#33" {
			t.Fatalf("#20 waits for %q, want #33", w[20])
		}
		if got := sf.reads - before; got != 3 {
			t.Fatalf("copy %d without the database read %d refs, want 3", i+1, got)
		}
	}
	db := &memClosed{}
	before := sf.reads
	if w := waitsOf(t, closedCopy(t, sf, db, &clock)); w[20] != "#33" {
		t.Fatalf("#20 waits for %q, want #33", w[20])
	}
	if got := sf.reads - before; got != 3 {
		t.Fatalf("the first copy read %d refs, want 3", got)
	}
	if !db.has(31) || !db.has(32) || db.has(33) {
		t.Fatalf("saved %v, want the closed #31 and #32 only", db.rows)
	}
	clock = clock.Add(closedFor - time.Minute)
	second := closedCopy(t, sf, db, &clock)
	before = sf.reads
	if w := waitsOf(t, second); w[20] != "#33" {
		t.Fatalf("#20 waits for %q on the second copy, want #33", w[20])
	}
	if got := sf.reads - before; got != 1 {
		t.Fatalf("the second copy read %d refs, want 1 (only the open #33)", got)
	}
	// Once #33 closes too, the task is free on the second copy, from one
	// read.
	sf.states[33] = "closed"
	second.Invalidate("acme/app") // #33's webhook
	before = sf.reads
	if res := next(t, second, "builder-1"); res.Task == nil || res.Task.Ref != "#20" {
		t.Fatalf("got %+v, want #20", res)
	}
	if got := sf.reads - before; got != 1 {
		t.Fatalf("read %d refs, want only #33", got)
	}
}

// A saved closed state is used only within closedFor of its read: past it
// the ref is read from the git host again.
func TestSavedClosedStatesExpire(t *testing.T) {
	t.Parallel()
	sf := &stateFake{fake: orderFake("After: #31"), states: map[int]string{31: "closed"}}
	clock := now
	db := &memClosed{}
	waitsOf(t, closedCopy(t, sf, db, &clock))
	clock = clock.Add(closedFor)
	db.mu.Lock()
	db.rows["acme/app"][31] = now // as if the writer hadn't deleted it yet
	db.mu.Unlock()
	before := sf.reads
	waitsOf(t, closedCopy(t, sf, db, &clock))
	if sf.reads == before {
		t.Fatal("a closed state older than closedFor was used")
	}
}

// A reopened prerequisite (the "reopened" webhook calls RestoreTask) drops
// its saved state, so no copy counts it as done from the row, and the next
// decision reads it again.
func TestReopenedPrerequisiteDropsItsSavedState(t *testing.T) {
	t.Parallel()
	sf := &stateFake{fake: orderFake("After: #31"), states: map[int]string{31: "closed"}}
	clock := now
	db := &memClosed{}
	first := closedCopy(t, sf, db, &clock)
	if w := waitsOf(t, first); w[20] != "" {
		t.Fatalf("#20 waits for %q, want nothing", w[20])
	}
	sf.states[31] = "open"
	first.Invalidate("acme/app")
	first.RestoreTask("acme/app", 31)
	if db.has(31) {
		t.Fatal("the reopened #31 is still saved as closed")
	}
	before := sf.reads
	if w := waitsOf(t, first); w[20] != "#31" {
		t.Fatalf("#20 waits for %q after #31 was reopened, want #31", w[20])
	}
	if sf.reads == before {
		t.Fatal("#31 wasn't read again after it was reopened")
	}
	if w := waitsOf(t, closedCopy(t, sf, db, &clock)); w[20] != "#31" {
		t.Fatalf("another copy: #20 waits for %q, want #31", w[20])
	}
}

// If deleting a reopened issue's saved state fails, this copy uses no
// saved state of the repository read before then (fail closed): it reads
// the git host, which says open.
func TestReopenedPrerequisiteFailedDeleteFailsClosed(t *testing.T) {
	t.Parallel()
	sf := &stateFake{fake: orderFake("After: #31"), states: map[int]string{31: "closed"}}
	clock := now
	db := &memClosed{}
	r := closedCopy(t, sf, db, &clock)
	waitsOf(t, r)
	db.failGo = true
	sf.states[31] = "open"
	clock = clock.Add(time.Minute)
	r.RestoreTask("acme/app", 31)
	if !db.has(31) {
		t.Fatal("test setup: the row should still be there")
	}
	if w := waitsOf(t, r); w[20] != "#31" {
		t.Fatalf("#20 waits for %q, want #31 (the saved row can't be trusted)", w[20])
	}
}

// A closed read saved while the repository changed (a reopen in between)
// is deleted again, so it is never left saved.
func TestClosedReadSavedDuringAChangeIsDeleted(t *testing.T) {
	t.Parallel()
	sf := &stateFake{fake: orderFake(""), states: map[int]string{}}
	clock := now
	db := &memClosed{}
	r := closedCopy(t, sf, db, &clock)
	r.mu.Lock()
	gen := r.gen["acme/app"]
	r.mu.Unlock()
	r.saveClosed(context.Background(), "acme/app", 31, clock, gen)
	if !db.has(31) {
		t.Fatal("a closed read wasn't saved")
	}
	r.Invalidate("acme/app") // gen moves on
	r.saveClosed(context.Background(), "acme/app", 32, clock, gen)
	if db.has(32) {
		t.Fatal("a closed read saved during a change was left saved")
	}
}

// With the database down, prerequisites are read from the git host as
// before; a read that fails counts as not done.
func TestClosedStoreDownReadsTheGitHost(t *testing.T) {
	t.Parallel()
	sf := &stateFake{fake: orderFake("After: #31, #32"), states: map[int]string{31: "closed"}}
	clock := now
	db := &memClosed{failRead: true, failSave: true}
	before := sf.reads
	w := waitsOf(t, closedCopy(t, sf, db, &clock))
	if w[20] != "#32 (can't read it)" {
		t.Fatalf("#20 waits for %q, want #32 (can't read it)", w[20])
	}
	if got := sf.reads - before; got != 2 {
		t.Fatalf("read %d refs, want 2", got)
	}
	// Saved rows that can't be read are never counted as done either.
	db.failRead, db.failSave = false, false
	db.rows = map[string]map[int]time.Time{"acme/app": {32: clock}}
	db.failRead = true
	if w := waitsOf(t, closedCopy(t, sf, db, &clock)); w[20] != "#32 (can't read it)" {
		t.Fatalf("#20 waits for %q, want #32 (can't read it)", w[20])
	}
}

// The saved rows are bounded per repository (maxStates), the oldest first.
func TestSavedClosedStatesAreBounded(t *testing.T) {
	t.Parallel()
	sf := &stateFake{fake: orderFake(""), states: map[int]string{}}
	clock := now
	db := &memClosed{}
	r := closedCopy(t, sf, db, &clock)
	for n := 1; n <= maxStates+5; n++ {
		clock = clock.Add(time.Millisecond)
		r.saveClosed(context.Background(), "acme/app", n, clock, 0)
	}
	db.mu.Lock()
	got := len(db.rows["acme/app"])
	db.mu.Unlock()
	if got != maxStates || db.has(1) || !db.has(maxStates+5) {
		t.Fatalf("kept %d rows, want the newest %d", got, maxStates)
	}
}

// Saved states read just before a reopen (the rows were read, then the
// "reopened" webhook arrived) aren't used: the git host is read.
func TestReopenWhileSavedStatesAreReadIsNotDone(t *testing.T) {
	t.Parallel()
	sf := &stateFake{fake: orderFake("After: #31"), states: map[int]string{31: "closed"}}
	clock := now
	db := &memClosed{}
	waitsOf(t, closedCopy(t, sf, db, &clock))
	r := closedCopy(t, sf, db, &clock)
	db.onRead = func() { // the rows read still hold #31
		sf.states[31] = "open"
		r.RestoreTask("acme/app", 31)
	}
	q, err := r.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Tasks) == 0 || q.Tasks[0].Number != 20 || q.Tasks[0].WaitsFor != "#31" {
		t.Fatalf("queue = %+v, want #20 waiting for #31", q.Tasks)
	}
}

// Two copies on one database (#3720): copy B reads #31 as closed, then the
// "reopened" event reaches copy A, which marks it before B saves its read.
// B's late save is refused, so the row never comes back: B, A and a new
// copy all keep #20 waiting for #31. Once #31 closes again, a read made
// after the reopen is saved and used as before.
func TestLateSaveAfterAReopenOnAnotherCopy(t *testing.T) {
	t.Parallel()
	sf := &stateFake{fake: orderFake("After: #31"), states: map[int]string{31: "closed"}}
	clock := now
	db := &memClosed{clock: &clock}
	a := closedCopy(t, sf, db, &clock)
	b := closedCopy(t, sf, db, &clock)
	sf.afterRead = func() { // B has read #31 as closed; A gets "reopened"
		sf.states[31] = "open"
		clock = clock.Add(time.Second)
		a.RestoreTask("acme/app", 31)
	}
	if w := waitsOf(t, b); w[20] != "#31" {
		t.Fatalf("B: #20 waits for %q after #31 was reopened, want #31", w[20])
	}
	if db.has(31) {
		t.Fatal("B's late save brought the reopened #31 back")
	}
	clock = clock.Add(time.Minute)
	if res := next(t, b, "builder-1"); res.Task != nil && res.Task.Ref == "#20" {
		t.Fatal("B handed out #20, which waits for the reopened #31")
	}
	for name, r := range map[string]*Router{"A": a, "a new copy": closedCopy(t, sf, db, &clock)} {
		if w := waitsOf(t, r); w[20] != "#31" {
			t.Fatalf("%s: #20 waits for %q, want #31", name, w[20])
		}
	}
	// Closed again: saved, and another copy uses it without a read.
	sf.states[31] = "closed"
	clock = clock.Add(time.Minute)
	if w := waitsOf(t, a); w[20] != "" {
		t.Fatalf("A: #20 waits for %q after #31 closed again", w[20])
	}
	if !db.has(31) {
		t.Fatal("a read made after the reopen wasn't saved")
	}
	before := sf.reads
	if w := waitsOf(t, closedCopy(t, sf, db, &clock)); w[20] != "" || sf.reads != before {
		t.Fatalf("a new copy: #20 waits for %q, %d reads; want nothing, from the saved row", w[20], sf.reads-before)
	}
}

func TestNotTaskWaits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("open issue that isn't a task", func(t *testing.T) {
		t.Parallel()
		sf := &stateFake{fake: orderFake("After: #31"), states: map[int]string{31: "open"}}
		r := newRouter(t, sf.fake)
		r.Src = sf
		got := r.NotTaskWaits(ctx, "acme/app")
		if len(got) != 1 || got[0].Ref != "#20" || len(got[0].On) != 1 || got[0].On[0] != "#31" {
			t.Fatalf("got %+v, want #20 waiting for #31", got)
		}
	})
	t.Run("a task in the list isn't listed", func(t *testing.T) {
		t.Parallel()
		f := orderFake("After: #21")
		sf := &stateFake{fake: f}
		r := newRouter(t, f)
		r.Src = sf
		if got := r.NotTaskWaits(ctx, "acme/app"); len(got) != 0 {
			t.Fatalf("got %+v, want none: #21 is a task", got)
		}
	})
	t.Run("unreadable ref is left out", func(t *testing.T) {
		t.Parallel()
		sf := &stateFake{fake: orderFake("After: #31"), states: map[int]string{}}
		r := newRouter(t, sf.fake)
		r.Src = sf
		if got := r.NotTaskWaits(ctx, "acme/app"); len(got) != 0 {
			t.Fatalf("got %+v, want none: #31 can't be read", got)
		}
		if q, _ := r.Queue(ctx, "acme/app"); q.Tasks[0].WaitsFor != "#31 (can't read it)" {
			t.Fatalf("queue = %+v", q.Tasks)
		}
	})
}

// A 404 reads as missing, apart from a read that failed; both hold the task
// exactly as before, with the same words (#5177).
func TestMissingPrerequisiteWaitsLikeAnUnreadableOne(t *testing.T) {
	sf := &stateFake{fake: orderFake("After: #404, #503"), missing: map[int]bool{404: true}}
	r := newRouter(t, sf.fake)
	r.Src = sf
	res := next(t, r, "builder-1")
	if res.Task == nil || res.Task.Ref != "#21" {
		t.Fatalf("got %+v, want #21: #20 must still wait", res)
	}
	q, err := r.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	var got Queued
	for _, qt := range q.Tasks {
		if qt.Ref == "#20" {
			got = qt
		}
	}
	if got.WaitsFor != "#404 (doesn't exist), #503 (can't read it)" {
		t.Fatalf("waits for %q", got.WaitsFor)
	}
	if !reflect.DeepEqual(got.AfterMissing, []int{404}) {
		t.Fatalf("AfterMissing = %v, want only #404 (#503 failed to read)", got.AfterMissing)
	}
}

// #5174: a number the git host says doesn't exist is named on its own, in
// next_task's answer and in the queue's line, with the first task it holds;
// a number that failed to read is never called missing. Both hold the task.
func TestMissingPrerequisiteIsNamedWhenNothingIsFree(t *testing.T) {
	t.Parallel()
	only := func(f *fake) *fake {
		f.issues = f.issues[:1]
		return f
	}
	t.Run("not found", func(t *testing.T) {
		t.Parallel()
		sf := &stateFake{fake: only(orderFake("After: #404")), missing: map[int]bool{404: true}}
		r := newRouter(t, sf.fake)
		r.Src = sf
		res := next(t, r, "builder-1")
		if res.Task != nil || res.Status != Wait {
			t.Fatalf("got %+v, want a wait: #20 must not go out", res)
		}
		if want := "1 task names an After: issue that doesn't exist: #20 (After #404). Fix its After: line."; !strings.Contains(res.Reason, want) {
			t.Fatalf("reason %q lacks %q", res.Reason, want)
		}
		q, err := r.Queue(context.Background(), "acme/app")
		if err != nil {
			t.Fatal(err)
		}
		if want := "Nothing to start. 1 task names an After: issue that doesn't exist: #20 (After #404). Fix its After: line."; q.NothingStartable != want {
			t.Fatalf("held line %q, want %q", q.NothingStartable, want)
		}
	})
	t.Run("can't be read", func(t *testing.T) {
		t.Parallel()
		sf := &stateFake{fake: only(orderFake("After: #404")), states: map[int]string{}}
		r := newRouter(t, sf.fake)
		r.Src = sf
		res := next(t, r, "builder-1")
		if res.Task != nil || strings.Contains(res.Reason, "doesn't exist") {
			t.Fatalf("got %+v: held, but not called missing", res)
		}
		q, err := r.Queue(context.Background(), "acme/app")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(q.NothingStartable, "doesn't exist") || q.NothingStartable == "" {
			t.Fatalf("held line %q", q.NothingStartable)
		}
	})
}

// #5174: a not-found answer is remembered as long as a closed one: no new
// read before closedFor, one after.
func TestMissingPrerequisiteIsRemembered(t *testing.T) {
	t.Parallel()
	sf := &stateFake{fake: orderFake("After: #404"), missing: map[int]bool{404: true}}
	r := newRouter(t, sf.fake)
	r.Src = sf
	clock := time.Now()
	r.Now = func() time.Time { return clock }
	read := func() {
		r.Invalidate("acme/app")
		if _, err := r.Queue(context.Background(), "acme/app"); err != nil {
			t.Fatal(err)
		}
	}
	read()
	if sf.reads != 1 {
		t.Fatalf("reads = %d, want 1", sf.reads)
	}
	clock = clock.Add(closedFor - time.Minute) // past the task list's age
	read()
	if sf.reads != 1 {
		t.Fatalf("reads = %d, want still 1 within %v", sf.reads, closedFor)
	}
	clock = clock.Add(2 * time.Minute)
	read()
	if sf.reads != 2 {
		t.Fatalf("reads = %d, want 2 after %v", sf.reads, closedFor)
	}
}

// "Waiting on one task" names where the wait ends, not the blocker the
// tasks named (#5652).
func TestBlockerRoots(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("a task that waits for an issue that isn't a task", func(t *testing.T) {
		t.Parallel()
		// #21 is a task; #20 waits for #21 and #21 waits for #31 (open, no task).
		f := orderFake("After: #21")
		f.issues[1].Body = "Paths: c/**\nAfter: #31"
		sf := &stateFake{fake: f, states: map[int]string{31: "open"}}
		r := newRouter(t, f)
		r.Src = sf
		got := r.BlockerRoots(ctx, "acme/app", map[string][]string{"#21": {"#20"}})
		if want := (BlockerRoot{Ref: "#31", NotTask: true}); got["#21"] != want {
			t.Fatalf("got %+v, want %+v", got["#21"], want)
		}
	})
	t.Run("a closed blocker is replaced by what is still open", func(t *testing.T) {
		t.Parallel()
		// #20 waits for #30 (closed) and #21 (a task with nothing left to wait for).
		f := orderFake("After: #30, #21")
		sf := &stateFake{fake: f, states: map[int]string{30: "closed"}}
		r := newRouter(t, f)
		r.Src = sf
		got := r.BlockerRoots(ctx, "acme/app", map[string][]string{"#30": {"#20"}})
		if want := (BlockerRoot{Ref: "#21"}); got["#30"] != want {
			t.Fatalf("got %+v, want %+v", got["#30"], want)
		}
	})
	t.Run("a closed blocker with nothing open after it is gone", func(t *testing.T) {
		t.Parallel()
		f := orderFake("After: #30")
		sf := &stateFake{fake: f, states: map[int]string{30: "closed"}}
		r := newRouter(t, f)
		r.Src = sf
		got := r.BlockerRoots(ctx, "acme/app", map[string][]string{"#30": {"#20"}})
		if !got["#30"].Gone {
			t.Fatalf("got %+v, want gone", got["#30"])
		}
	})
}
