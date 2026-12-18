package web

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
)

// heldQueue is a workQueue whose workers start only when the test runs
// them, so nothing depends on timing.
func heldQueue(workers, max int) (*workQueue, *[]func(), *sync.WaitGroup, *bytes.Buffer) {
	var wg sync.WaitGroup
	var logs bytes.Buffer
	q := newWorkQueue(workers, max, &wg, slog.New(slog.NewTextHandler(&logs, nil)))
	var started []func()
	q.spawn = func(f func()) { started = append(started, f) }
	return q, &started, &wg, &logs
}

func TestWebhookWorkMergesWaiting(t *testing.T) {
	t.Parallel()
	q, started, wg, _ := heldQueue(4, 10)
	var ran []string
	for _, v := range []string{"first", "second", "third"} {
		if !q.add("main|o/r|abc|check|ci", true, func() { ran = append(ran, v) }) {
			t.Fatalf("add %s: not taken", v)
		}
	}
	q.add("main|o/r|def|check|ci", true, func() { ran = append(ran, "other") })
	if len(*started) != 2 {
		t.Fatalf("workers started = %d, want 2 (one per piece of work waiting)", len(*started))
	}
	for _, f := range *started {
		f()
	}
	wg.Wait()
	if !slices.Equal(ran, []string{"third", "other"}) {
		t.Fatalf("ran %v, want the newest of the burst once, then the other commit", ran)
	}
	if len(q.items) != 0 || q.running != 0 {
		t.Fatalf("left %d items, %d running", len(q.items), q.running)
	}
}

func TestWebhookWorkWhileRunning(t *testing.T) {
	t.Parallel()
	var wg sync.WaitGroup
	q := newWorkQueue(4, 10, &wg, nil)
	inRead, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var ran []string
	note := func(v string) { mu.Lock(); ran = append(ran, v); mu.Unlock() }
	q.add("main|k", true, func() { note("first"); close(inRead); <-release })
	q.add("outside|k", false, func() { note("outside first"); <-release })
	<-inRead // "main|k" is running; "outside|k" may be too

	// again: kept to run once more after the read, the newest only.
	q.add("main|k", true, func() { note("second") })
	q.add("main|k", true, func() { note("third") })
	// Without again, work whose key is running is dropped; work waiting
	// is merged, so either way one read is made for "outside|k".
	q.mu.Lock()
	outsideRunning := !q.items["outside|k"].waiting
	q.mu.Unlock()
	taken := q.add("outside|k", false, func() { note("outside second") })
	if outsideRunning && taken {
		t.Fatal("work for a running key without again was taken")
	}
	close(release)
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if slices.Contains(ran, "second") || !slices.Contains(ran, "third") {
		t.Fatalf("ran %v, want first then third (second merged away)", ran)
	}
	if n := len(ran); n != 3 {
		t.Fatalf("ran %v, want 3 reads: main twice, outside once", ran)
	}
	if slices.Index(ran, "first") > slices.Index(ran, "third") {
		t.Fatalf("ran %v: the re-run came before the first", ran)
	}
}

func TestWebhookWorkCapsWorkersAndQueue(t *testing.T) {
	t.Parallel()
	q, started, wg, logs := heldQueue(2, 3)
	var ran []string
	for _, k := range []string{"a", "b", "c", "d", "e"} {
		q.add(k, false, func() { ran = append(ran, k) })
	}
	if len(*started) != 2 {
		t.Fatalf("workers started = %d, want the cap of 2", len(*started))
	}
	if len(q.order) != 3 {
		t.Fatalf("waiting = %d, want the cap of 3", len(q.order))
	}
	if n := strings.Count(logs.String(), "dropped the oldest"); n != 2 {
		t.Fatalf("drop lines = %d, want 2:\n%s", n, logs.String())
	}
	(*started)[0]() // one worker drains the queue; the other finds none
	(*started)[1]()
	wg.Wait()
	if !slices.Equal(ran, []string{"c", "d", "e"}) {
		t.Fatalf("ran %v, want the 3 newest", ran)
	}
	// A dropped key can be queued again.
	q.add("a", false, func() { ran = append(ran, "a") })
	(*started)[2]()
	wg.Wait()
	if ran[len(ran)-1] != "a" {
		t.Fatalf("ran %v, want a after it was dropped", ran)
	}
}

func TestWebhookWorkPanicKeepsWorker(t *testing.T) {
	t.Parallel()
	q, started, wg, logs := heldQueue(1, 10)
	ok := false
	q.add("bad", false, func() { panic("boom") })
	q.add("good", false, func() { ok = true })
	(*started)[0]()
	wg.Wait()
	if !ok || !strings.Contains(logs.String(), "boom") {
		t.Fatalf("after a panic: good ran %v, logs %s", ok, logs.String())
	}
}
