package web

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/codehost/codehosttest"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mergequeue"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/testdb"
)

// trainSplitSite is trainSite with open pull requests #1 to #n (each
// touching its own file), and the base branch's head a full SHA after each
// merge, so the next half is built from it.
func trainSplitSite(t *testing.T, n int) (*Server, *trainOpsFake, *memTrains) {
	t.Helper()
	app, ops, mem, f := trainSite(t)
	for i := 4; i <= n; i++ {
		f.AddChange("r1", i, trainSHA(itoa(i)), codehost.Files{Paths: []string{"f" + itoa(i)}})
	}
	ops.alias = map[string]string{}
	app.train().host = aliasHost{Fake: f, ops: ops}
	return app, ops, mem
}

// aliasHost is the made-up host with the base branch's full SHAs (the
// fake's alias) holding the files of the train commit they stand for.
type aliasHost struct {
	*codehosttest.Fake
	ops *trainOpsFake
}

func (h aliasHost) SameTree(ctx context.Context, id, a, b string) (bool, error) {
	h.ops.mu.Lock()
	if x, ok := h.ops.alias[a]; ok {
		a = x
	}
	if x, ok := h.ops.alias[b]; ok {
		b = x
	}
	h.ops.mu.Unlock()
	return h.Fake.SameTree(ctx, id, a, b)
}

// readyAll marks pull requests ready on their heads and builds one train
// of them all.
func readyAll(t *testing.T, app *Server, prs ...int) {
	t.Helper()
	st := app.train()
	st.mu.Lock()
	for _, n := range prs {
		st.marks.Put(checkKey("acme/app", n), trainMark{head: trainSHA(itoa(n)), ready: app.Now()})
	}
	st.mu.Unlock()
	if !app.trainBuild(context.Background(), "acme/app", "main") {
		t.Fatal("no train built")
	}
}

// runTrains sends CI finishing on each running train in turn until none
// runs (at most max trains), as each train's CI event would.
func runTrains(t *testing.T, app *Server, ts MergeTrainStore, max int) {
	t.Helper()
	for i := 0; i < max; i++ {
		cur, ok, err := ts.MergeTrainRunning(context.Background(), "acme/app")
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return
		}
		trainCIEvent(t, app, cur.Number)
	}
	t.Fatalf("still running after %d trains", max)
}

func isLeft(app *Server, pr int) bool {
	st := app.train()
	st.mu.Lock()
	defer st.mu.Unlock()
	m, ok := st.marks.Get(checkKey("acme/app", pr))
	return ok && m.left && m.head == trainSHA(itoa(pr))
}

// A train of 6 with one pull request that breaks it: the train splits in
// halves, down to that one tested alone, twice. It leaves the train (left
// on its head, its train ended red so it never joins another on that head,
// and checked again to merge on its own); the other 5 merge, in train
// order. Every train's branch is deleted.
func TestTrainSplitFindsTheBreakingPull(t *testing.T) {
	t.Parallel()
	app, ops, mem := trainSplitSite(t, 6)
	ops.breaks = map[int]bool{4: true}
	readyAll(t, app, 1, 2, 3, 4, 5, 6)
	if r := running(t, mem); len(r.Pulls) != 6 {
		t.Fatalf("train of %d", len(r.Pulls))
	}
	clear(app.queue().due)
	runTrains(t, app, mem, 20)
	if landed, _ := ops.got(); !slices.Equal(landed, []int{1, 2, 3, 5, 6}) {
		t.Fatalf("merged %v, want 1, 2, 3, 5 and 6; ended %v", landed, mem.endedWhy())
	}
	// [1-6] red; [1,2,3] lands; [4,5,6] red; [4,5] red; [4] red; [4] red
	// again; [5] lands; [6] lands.
	want := []string{"#1 split", "#2 landed", "#3 split", "#4 split", "#5 split", "#6 red", "#7 landed", "#8 landed"}
	if got := mem.endedWhy(); !slices.Equal(got, want) {
		t.Errorf("ended %v, want %v", got, want)
	}
	if !isLeft(app, 4) {
		t.Error("#4 isn't left out of trains on its head")
	}
	if failed, _ := mem.MergeTrainFailed(context.Background(), "acme/app", 4, trainSHA("4")); !failed {
		t.Error("#4's train isn't saved as failed")
	}
	for _, n := range []int{1, 2, 3, 5, 6} {
		if failed, _ := mem.MergeTrainFailed(context.Background(), "acme/app", n, trainSHA(itoa(n))); failed {
			t.Errorf("#%d counts as failed", n)
		}
	}
	if q := queuedPRs(app); !q[4] {
		t.Errorf("checked again: %v, want #4", q)
	}
	for n := 1; n <= 8; n++ {
		if _, _, ok := ops.f.Branch("r1", "mergepace/train/"+itoa(n)); ok {
			t.Errorf("train %d's branch is still there", n)
		}
	}
}

// A single pull request whose check fails alone once and passes when
// tested again is flaky, not blamed: it merges, and a flaky event names its
// check.
func TestTrainSplitFlakyRetried(t *testing.T) {
	t.Parallel()
	app, ops, mem := trainSplitSite(t, 2)
	ops.flaky = map[int]int{1: 2} // red in the train of two, and alone once
	readyAll(t, app, 1, 2)
	runTrains(t, app, mem, 10)
	if landed, _ := ops.got(); !slices.Equal(landed, []int{1, 2}) {
		t.Fatalf("merged %v, want 1 and 2", landed)
	}
	want := []string{"#1 split", "#2 split", "#3 landed", "#4 landed"}
	if got := mem.endedWhy(); !slices.Equal(got, want) {
		t.Errorf("ended %v, want %v", got, want)
	}
	if isLeft(app, 1) {
		t.Error("the flaky pull request was blamed")
	}
	var flaky []events.Event
	for _, e := range app.Events.Recent("acme/app", 50) {
		if e.Kind == events.Flaky {
			flaky = append(flaky, e)
		}
	}
	if len(flaky) != 1 || flaky[0].PR != 1 || !strings.Contains(flaky[0].Detail, "test") {
		t.Errorf("flaky events %+v, want one for #1's test", flaky)
	}
}

// A retry that passes on other commits than the failed run (#6271): the
// base branch moved between the single pull request's failed run and its
// retry, so the retry tested another commit. It still merges, but no flaky
// event is recorded: a pass on other commits says nothing about the
// failure. The retry is saved with the commits the failed run tested.
func TestTrainSplitRetryOnAnotherBaseIsNotFlaky(t *testing.T) {
	t.Parallel()
	app, ops, mem := trainSplitSite(t, 2)
	ops.flaky = map[int]int{1: 2} // red in the train of two, and alone once
	readyAll(t, app, 1, 2)
	trainCIEvent(t, app, 1) // [1,2] red: [1] is built
	first := running(t, mem)
	if first.Number != 2 || len(first.Pulls) != 1 || first.Pulls[0].PR != 1 || first.RetryCheck != "" {
		t.Fatalf("the first run of #1 alone: %+v", first)
	}
	ops.mu.Lock()
	ops.base = trainSHA("ba5e2") // main moved meanwhile
	ops.mu.Unlock()
	trainCIEvent(t, app, 2) // [1] red alone: its retry is built on the new base
	retry := running(t, mem)
	if retry.RetryCheck != "test" || retry.RetryBase != first.Base || retry.RetryHead != trainSHA("1") || retry.Base != trainSHA("ba5e2") {
		t.Fatalf("the retry: %+v, want the first run's commits %s and %s saved", retry, first.Base, trainSHA("1"))
	}
	runTrains(t, app, mem, 10)
	if landed, _ := ops.got(); !slices.Equal(landed, []int{1, 2}) {
		t.Fatalf("merged %v, want 1 and 2", landed)
	}
	for _, e := range app.Events.Recent("acme/app", 50) {
		if e.Kind == events.Flaky {
			t.Errorf("a pass on another base counted as flaky: %+v", e)
		}
	}
}

// A retry saved before the first run's commits were (a train saved before
// #6271's migration) records no flaky event when it passes: it can't be
// told to have tested the same commits (fail closed). It still merges.
func TestTrainSplitRetryWithoutFirstCommitsIsNotFlaky(t *testing.T) {
	t.Parallel()
	app, ops, mem := trainSplitSite(t, 2)
	ops.flaky = map[int]int{1: 2}
	readyAll(t, app, 1, 2)
	trainCIEvent(t, app, 1)
	trainCIEvent(t, app, 2)
	mem.mu.Lock()
	if mem.run == nil || mem.run.RetryCheck != "test" {
		mem.mu.Unlock()
		t.Fatal("no retry runs")
	}
	mem.run.RetryBase, mem.run.RetryHead = "", "" // as saved before the migration
	mem.mu.Unlock()
	app.forgetTrainKnown("acme/app")
	runTrains(t, app, mem, 10)
	if landed, _ := ops.got(); !slices.Equal(landed, []int{1, 2}) {
		t.Fatalf("merged %v, want 1 and 2", landed)
	}
	for _, e := range app.Events.Recent("acme/app", 50) {
		if e.Kind == events.Flaky {
			t.Errorf("a retry with no first commits counted as flaky: %+v", e)
		}
	}
}

// A red half merges nothing, and a new push takes a pull request out of a
// split: from the half testing now (the split goes on without it) and from
// a half still waiting (dropped from it). Neither merges.
func TestTrainSplitRedHalfAndPushTakeOut(t *testing.T) {
	t.Parallel()
	app, ops, mem := trainSplitSite(t, 4)
	ops.breaks = map[int]bool{3: true}
	readyAll(t, app, 1, 2, 3, 4)
	trainCIEvent(t, app, 1)
	r := running(t, mem)
	if r.Number != 2 || len(r.Pulls) != 2 || r.Pulls[0].PR != 1 || len(r.Halves) != 1 || len(r.Halves[0]) != 2 || r.SplitOf != 1 {
		t.Fatalf("first half %+v", r)
	}
	push := func(pr int) { t.Helper(); trainPush(t, app, pr) }
	push(4) // waiting in [3, 4]
	if r := running(t, mem); r.Number != 2 || len(r.Halves) != 1 || !slices.Equal(prsOf(r.Halves[0]), []int{3}) {
		t.Fatalf("after #4's push: %+v", r)
	}
	push(2) // in the half testing now
	r = running(t, mem)
	if r.Number != 3 || !slices.Equal(prsOf(r.Pulls), []int{1}) || len(r.Halves) != 1 {
		t.Fatalf("after #2's push: %+v", r)
	}
	if got := mem.endedWhy(); !slices.Equal(got, []string{"#1 split", "#2 out"}) {
		t.Errorf("ended %v", got)
	}
	runTrains(t, app, mem, 10)
	if landed, _ := ops.got(); !slices.Equal(landed, []int{1}) {
		t.Fatalf("merged %v, want only #1", landed)
	}
	if !isLeft(app, 3) {
		t.Error("#3 wasn't blamed")
	}
}

// trainPush is a new push to pull request pr (a new head) delivered to
// app, as its webhook would.
func trainPush(t *testing.T, app *Server, pr int) {
	t.Helper()
	var p webhookPayload
	body := `{"action":"synchronize","repository":{"full_name":"acme/app"},"pull_request":{"number":` + itoa(pr) + `,"state":"open","head":{"sha":"` + trainSHA(itoa(pr)+"9") + `"}}}`
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatal(err)
	}
	app.forgetTrainKnown("acme/app")
	app.noteMergeQueue(context.Background(), "pull_request", &p)
}

func prsOf(ps []store.MergeTrainPull) []int {
	out := make([]int, len(ps))
	for i, p := range ps {
		out[i] = p.PR
	}
	return out
}

// Main's tests failing (or the stop after a bad merge) stop a split: the
// red train ends, nothing more is built or merged, and its pull requests
// are checked again, to merge as without trains.
func TestTrainSplitStopsWhenHalted(t *testing.T) {
	t.Parallel()
	app, ops, mem := trainSplitSite(t, 4)
	ops.breaks = map[int]bool{3: true}
	readyAll(t, app, 1, 2, 3, 4)
	clear(app.queue().due)
	ops.mu.Lock()
	ops.halt = true
	ops.mu.Unlock()
	trainCIEvent(t, app, 1)
	if _, ok, _ := mem.MergeTrainRunning(context.Background(), "acme/app"); ok {
		t.Fatal("a half was built while merges are stopped")
	}
	if got := mem.endedWhy(); !slices.Equal(got, []string{"#1 split"}) {
		t.Errorf("ended %v", got)
	}
	if landed, _ := ops.got(); len(landed) != 0 {
		t.Errorf("merged %v", landed)
	}
	if q := queuedPRs(app); !q[1] || !q[2] || !q[3] || !q[4] {
		t.Errorf("checked again: %v, want all four", q)
	}
}

// A restart in the middle of a split (a new server on the same database,
// nothing in memory) carries on from the saved halves: the half's CI
// finishing on the new server lands it, and the split goes on to find the
// pull request that breaks it.
func TestTrainSplitSurvivesARestart(t *testing.T) {
	t.Parallel()
	url := testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
	ctx := context.Background()
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	app, ops, _ := trainSplitSite(t, 4)
	app.train().store = db
	ops.breaks = map[int]bool{3: true}
	readyAll(t, app, 1, 2, 3, 4)
	trainCIEvent(t, app, 1)
	r, ok, err := db.MergeTrainRunning(ctx, "acme/app")
	if err != nil || !ok || len(r.Pulls) != 2 || len(r.Halves) != 1 {
		t.Fatalf("the first half: %+v %v %v", r, ok, err)
	}

	again, _ := checkSite(t, "", "")
	st := again.train()
	st.ops, st.store, st.host, st.ciDelay = ops, db, aliasHost{Fake: ops.f, ops: ops}, 0
	runTrains(t, again, db, 10)
	if landed, _ := ops.got(); !slices.Equal(landed, []int{1, 2, 4}) {
		t.Fatalf("merged %v, want 1, 2 and 4", landed)
	}
	if failed, _ := db.MergeTrainFailed(ctx, "acme/app", 3, trainSHA("3")); !failed {
		t.Error("#3's train isn't saved as failed")
	}
	if failed, _ := db.MergeTrainFailed(ctx, "acme/app", 4, trainSHA("4")); failed {
		t.Error("#4 counts as failed")
	}
}

// trainCountHost is a train's code host that counts the repository reads and
// branch deletes, and calls onMerge (once set) before each merge into a
// train branch.
type trainCountHost struct {
	codehost.Host
	mu      sync.Mutex
	repos   int
	deletes map[string]int
	onMerge func(branch, head string)
}

// locked runs f with h's lock held.
func (h *trainCountHost) locked(f func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f()
}

func (h *trainCountHost) Repo(ctx context.Context, path string) (codehost.Repo, error) {
	h.locked(func() { h.repos++ })
	return h.Host.Repo(ctx, path)
}

func (h *trainCountHost) DeleteBranch(ctx context.Context, id, branch string) error {
	h.locked(func() {
		if h.deletes == nil {
			h.deletes = map[string]int{}
		}
		h.deletes[branch]++
	})
	return h.Host.DeleteBranch(ctx, id, branch)
}

func (h *trainCountHost) MergeInto(ctx context.Context, id, branch, head string) (string, error) {
	h.mu.Lock()
	on := h.onMerge
	h.mu.Unlock()
	if on != nil {
		on(branch, head)
	}
	return h.Host.MergeInto(ctx, id, branch, head)
}

// counts are the repository reads and each branch's deletes so far.
func (h *trainCountHost) counts() (int, map[string]int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.repos, maps.Clone(h.deletes)
}

// A pull request that leaves a split while another server copy builds the
// next half (#5981) is never built or saved at its old head: in the half
// being built (#1) or in a half still waiting (#4). The copy building it
// finds the train changed when it saves, deletes what it built and builds
// again from the halves as saved now.
func TestTrainSplitLeaveWhileBuilding(t *testing.T) {
	t.Parallel()
	for _, out := range []int{1, 4} {
		t.Run("#"+itoa(out), func(t *testing.T) {
			t.Parallel()
			app, ops, mem := trainSplitSite(t, 4)
			host := &trainCountHost{Host: aliasHost{Fake: ops.f, ops: ops}}
			app.train().host = host
			ops.breaks = map[int]bool{3: true}
			readyAll(t, app, 1, 2, 3, 4)

			// The second copy: its own memory, the same saved trains.
			other, _ := checkSite(t, "", "")
			st := other.train()
			st.ops, st.store, st.host, st.ciDelay = ops, mem, host, 0
			var once sync.Once
			host.mu.Lock()
			host.onMerge = func(branch, head string) {
				if branch == mergequeue.TrainBranch(2) {
					once.Do(func() { trainPush(t, other, out) })
				}
			}
			host.mu.Unlock()
			trainCIEvent(t, app, 1) // red: [1, 2] is built while #out leaves

			r := running(t, mem)
			if slices.Contains(prsOf(r.Pulls), out) || slices.ContainsFunc(r.Halves, func(h []store.MergeTrainPull) bool { return slices.Contains(prsOf(h), out) }) {
				t.Fatalf("#%d is still in the split: %+v", out, r)
			}
			if r.State != store.MergeTrainTesting || r.Branch == "" {
				t.Fatalf("the half isn't testing: %+v", r)
			}
			if _, merged, _ := ops.f.Branch("r1", r.Branch); slices.Contains(merged, trainSHA(itoa(out))) {
				t.Fatalf("#%d's old head is on %s: %v", out, r.Branch, merged)
			}
			host.mu.Lock()
			host.onMerge = nil
			host.mu.Unlock()
			runTrains(t, app, mem, 10)
			if landed, _ := ops.got(); slices.Contains(landed, out) {
				t.Fatalf("merged %v: #%d left the split", landed, out)
			}
		})
	}
}

// A green train deletes its branch once (Land does), with one read of the
// repository: no second read and DELETE after it lands (#5981). In a
// split, every train's branch is deleted exactly once too.
func TestTrainLandedDeletesItsBranchOnce(t *testing.T) {
	t.Parallel()
	t.Run("green", func(t *testing.T) {
		t.Parallel()
		app, ops, mem, f := trainSite(t)
		host := &trainCountHost{Host: f}
		app.train().host = host
		ready(app, 1, 2)
		ops.mu.Lock()
		ops.ciState = github.ChecksPassing
		ops.mu.Unlock()
		repos, _ := host.counts()
		trainCIEvent(t, app, running(t, mem).Number)
		if landed, _ := ops.got(); !slices.Equal(landed, []int{1, 2}) {
			t.Fatalf("merged %v", landed)
		}
		after, deletes := host.counts()
		if after-repos != 1 || deletes["mergepace/train/1"] != 1 || len(deletes) != 1 {
			t.Errorf("landing read the repository %d times and deleted %v, want once each", after-repos, deletes)
		}
	})
	t.Run("split", func(t *testing.T) {
		t.Parallel()
		app, ops, mem := trainSplitSite(t, 6)
		host := &trainCountHost{Host: aliasHost{Fake: ops.f, ops: ops}}
		app.train().host = host
		ops.breaks = map[int]bool{4: true}
		readyAll(t, app, 1, 2, 3, 4, 5, 6)
		runTrains(t, app, mem, 20)
		_, deletes := host.counts()
		for n := 1; n <= 8; n++ {
			if b := mergequeue.TrainBranch(n); deletes[b] != 1 {
				t.Errorf("%s deleted %d times, want once", b, deletes[b])
			}
		}
	})
}
