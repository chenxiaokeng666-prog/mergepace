package web

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// seedLive puts a slot for repo in the cards' cache: cards finished at, when
// has, and a read in flight that only the test ends (the returned func).
// A request that waited for it would hang the test, so none is timed.
func seedLive(app *Server, repo string, has bool, at time.Time, d liveData, running bool) (end func()) {
	done := make(chan struct{})
	c := &app.live
	c.Mu.Lock()
	defer c.Mu.Unlock()
	if c.M == nil {
		c.M = map[string]*liveSlot{}
	}
	sl := &liveSlot{D: d, Has: has, At: at, Used: at}
	if running {
		sl.Loading = done
	}
	c.M[strings.ToLower(repo)] = sl
	return func() { close(done) }
}

// #4692: /live never waits. Cards 30 minutes old (older than liveMaxAge)
// come back at once, with the line that says a read is running, while that
// read has not ended.
func TestLiveAnswersAtOnceWithOldCards(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	now := time.Now()
	app.Now = func() time.Time { return now }
	end := seedLive(app, "acme/app", true, now.Add(-30*time.Minute), liveData{Repo: "acme/app", Label: "agent-ready"}, true)
	defer end()

	// The read in flight has not ended; the answer came all the same.
	resp, err := noFollow().Get(srv.URL + "/r/acme/app/live")
	if err != nil {
		t.Fatal(err)
	}
	b := readAll(t, resp)
	if !strings.Contains(b, "Updated 30 minutes ago · updating") {
		t.Errorf("no updating line:\n%s", b)
	}
	if strings.Contains(b, liveLoadingMark) {
		t.Errorf("old cards answered with the loading row:\n%s", b)
	}
	if app.live.Reads != 0 {
		t.Errorf("%d reads started; the one in flight covers it", app.live.Reads)
	}
}

// Old cards with no read running start exactly one, and still answer first.
func TestLiveOldCardsStartOneRead(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	now := time.Now()
	app.Now = func() time.Time { return now }
	seedLive(app, "acme/app", true, now.Add(-30*time.Minute), liveData{Repo: "acme/app", Label: "agent-ready"}, false)

	for i := 0; i < 3; i++ {
		resp, err := noFollow().Get(srv.URL + "/r/acme/app/live")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	app.live.WG.Wait()
	app.live.Mu.Lock()
	reads := app.live.Reads
	app.live.Mu.Unlock()
	if reads != 1 {
		t.Errorf("%d reads started for requests on old cards, want 1", reads)
	}
}

// With no cards yet, /live answers with a loading row that asks again, and
// never holds the request for the read in flight.
func TestLiveWithNoCardsShowsLoadingRow(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	now := time.Now()
	app.Now = func() time.Time { return now }
	end := seedLive(app, "acme/app", false, time.Time{}, liveData{}, true)
	defer end()

	resp, err := noFollow().Get(srv.URL + "/r/acme/app/live")
	if err != nil {
		t.Fatal(err)
	}
	b := readAll(t, resp)
	if resp.StatusCode != 200 || !strings.Contains(b, liveLoadingMark) || !strings.Contains(b, "Loading") {
		t.Errorf("want a loading row that asks again, got %d:\n%s", resp.StatusCode, b)
	}
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The page is told when the read behind old cards ends, so "· updating"
// goes away with the new cards instead of waiting for the next minute.
func TestLiveOldCardsTellStreamsWhenReadEnds(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	now := time.Now()
	app.Now = func() time.Time { return now }
	seedLive(app, "acme/app", true, now.Add(-30*time.Minute), liveData{Repo: "acme/app", Label: "agent-ready"}, false)
	ch, end, ok := app.changes.subscribe("acme/app")
	if !ok {
		t.Fatal("can't subscribe")
	}
	defer end()

	resp, err := noFollow().Get(srv.URL + "/r/acme/app/live")
	if err != nil {
		t.Fatal(err)
	}
	if b := readAll(t, resp); !strings.Contains(b, "· updating") {
		t.Fatalf("no updating line:\n%s", b)
	}
	app.live.WG.Wait()
	select {
	case <-ch:
	default:
		t.Error("streams weren't told when the read behind old cards ended")
	}
}

// saveCards puts cards for repo in the saved store, read at at.
func saveCards(t *testing.T, st *MemoryLiveCards, repo string, d liveData, at time.Time) {
	t.Helper()
	data, err := encodeLive(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveLiveCards(context.Background(), repo, data, at); err != nil {
		t.Fatal(err)
	}
}

// gatedLiveCards holds LiveCards until gate is closed, so a test can send
// every event of a burst before the saved cards are in and a read can start.
type gatedLiveCards struct {
	*MemoryLiveCards
	gate chan struct{}
}

func (g *gatedLiveCards) LiveCards(ctx context.Context, repo string) ([]byte, time.Time, bool, error) {
	<-g.gate
	return g.MemoryLiveCards.LiveCards(ctx, repo)
}

// settleLive waits until nothing of the cards' is running: their own reads
// and the router's background rebuilds, whose end can mark the cards stale
// (OnRebuilt) after the cards' own reads are done. Without the second wait,
// a visit right after could find the cards stale and read again (#5076).
func settleLive(app *Server) {
	for range 3 {
		app.live.WG.Wait()
		app.Router.WaitReads()
	}
}

// #4736: an event for a repository with saved cards and no open page starts
// one read (a burst makes one) and saves it, so the next /live shows the new
// cards with no "· updating" line.
func TestEventRebuildsSavedCardsWithNobodyWatching(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	now := time.Now()
	app.Now = func() time.Time { return now }
	st := &MemoryLiveCards{}
	gate := make(chan struct{})
	app.KeepLiveCards(&gatedLiveCards{MemoryLiveCards: st, gate: gate})
	saveCards(t, st, "acme/app", liveData{Repo: "acme/app", Label: "agent-ready"}, now.Add(-30*time.Minute))

	// All five events land before the saved cards are in: an event that
	// came after the read began would rightly mark the cards stale again.
	for i := 0; i < 5; i++ {
		app.eventChanged(events.Event{Repo: "acme/app", Kind: events.ClaimGranted})
	}
	close(gate)
	settleLive(app)
	app.live.Mu.Lock()
	reads := app.live.Reads
	app.live.Mu.Unlock()
	if reads != 1 {
		t.Fatalf("%d reads for a burst of events, want 1", reads)
	}
	if _, _, found, _ := st.LiveCards(context.Background(), "acme/app"); !found {
		t.Fatal("the rebuilt cards weren't saved")
	}
	if _, at, _, _ := st.LiveCards(context.Background(), "acme/app"); !at.Equal(now) {
		t.Errorf("saved cards read at %v, want the rebuild's %v", at, now)
	}

	resp, err := noFollow().Get(srv.URL + "/r/acme/app/live")
	if err != nil {
		t.Fatal(err)
	}
	if b := readAll(t, resp); strings.Contains(b, "updating") || strings.Contains(b, "Updated") {
		t.Errorf("the next visit still shows old cards:\n%s", b)
	}
	settleLive(app)
	app.live.Mu.Lock()
	reads = app.live.Reads
	app.live.Mu.Unlock()
	if reads != 1 {
		t.Errorf("the visit started a read: %d reads, want 1", reads)
	}
}

// A repository with no saved cards is not read: no one looked at it.
func TestEventReadsNothingWithoutSavedCards(t *testing.T) {
	t.Parallel()

	app, _ := boardServer(t)
	app.KeepLiveCards(&MemoryLiveCards{})
	app.eventChanged(events.Event{Repo: "acme/quiet", Kind: events.ClaimGranted})
	app.live.WG.Wait()
	app.live.Mu.Lock()
	defer app.live.Mu.Unlock()
	if app.live.Reads != 0 {
		t.Errorf("%d reads for a repository with no saved cards", app.live.Reads)
	}
	if len(app.live.M) != 0 {
		t.Errorf("%d slots left behind for it", len(app.live.M))
	}
}

// Add from zero while Wait runs must not race, and Wait must return once
// the reads end.
func TestInflightAddWhileWaiting(t *testing.T) {
	t.Parallel()
	var f inflight
	done := make(chan struct{})
	go func() { f.Wait(); close(done) }()
	f.Add(1)
	go f.Done()
	<-done
	f.Wait()
}
