package web

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/ghapp"
)

// burstServer is a server with a fake clock and nothing running: the test
// looks at the queue itself.
func burstServer(t *testing.T) (*Server, *time.Time, func() int) {
	t.Helper()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	app := &Server{App: ghapp.New(99, testAppKey(t), "http://unused.invalid"), Now: func() time.Time { return now }}
	ready := func() int { // the jobs the check loop would take at this time
		q := app.queue()
		q.mu.Lock()
		defer q.mu.Unlock()
		n := 0
		for _, j := range q.due {
			if !j.at.After(now) {
				n++
			}
		}
		return n
	}
	return app, &now, ready
}

func runEvent(t *testing.T, pr int, sha string) *checkEvent {
	t.Helper()
	var ev checkEvent
	body := fmt.Sprintf(`{"head_sha":%q,"pull_requests":[{"number":%d,"url":"https://api.github.com/repos/acme/app/pulls/%d","base":{"repo":{"url":"https://api.github.com/repos/acme/app"}}}]}`, sha, pr, pr)
	if err := json.Unmarshal([]byte(body), &ev); err != nil {
		t.Fatal(err)
	}
	return &ev
}

// Ten check runs of one head within 5 seconds make one check, once the
// burst has ended; a second head makes a second.
func TestCheckRunBurstMakesOneCheck(t *testing.T) {
	t.Parallel()

	app, now, ready := burstServer(t)
	for i := 0; i < 10; i++ {
		app.queueChecks("check_run", "completed", "acme/app", 0, nil, runEvent(t, 7, "aaa"), nil, nil, "")
		*now = now.Add(500 * time.Millisecond)
	}
	app.queueChecks("check_run", "completed", "acme/app", 0, nil, runEvent(t, 8, "bbb"), nil, nil, "")
	q := app.queue()
	q.mu.Lock()
	n := len(q.due)
	q.mu.Unlock()
	if n != 2 {
		t.Fatalf("%d checks queued for two heads, want 2", n)
	}
	// Still inside the burst of the first head: nothing is due yet.
	*now = now.Add(checkBurst - time.Second)
	if got := ready(); got != 0 {
		t.Fatalf("%d checks due inside the burst, want 0", got)
	}
	*now = now.Add(500 * time.Millisecond)
	if got := ready(); got != 1 { // head aaa's burst ended; bbb's is 0.5 s younger
		t.Fatalf("%d checks due after the first burst, want 1", got)
	}
	*now = now.Add(500 * time.Millisecond)
	if got := ready(); got != 2 {
		t.Fatalf("%d checks due after both bursts, want 2", got)
	}
}

// Steady events never hold a check back longer than checkBurstMax, even
// while they keep arriving past it.
func TestCheckBurstIsCapped(t *testing.T) {
	t.Parallel()

	app, now, ready := burstServer(t)
	start := *now
	for *now = start; now.Sub(start) <= checkBurstMax+20*time.Second; *now = now.Add(5 * time.Second) {
		if now.Sub(start) < checkBurstMax {
			if got := ready(); got != 0 {
				t.Fatalf("%d checks due at %v, before the cap", got, now.Sub(start))
			}
		} else if now.Sub(start) == checkBurstMax {
			// Events are still arriving, yet the check is due at the cap.
			if got := ready(); got != 1 {
				t.Fatalf("%d checks due at the cap, want 1", got)
			}
		}
		app.queueChecks("check_run", "completed", "acme/app", 0, nil, runEvent(t, 7, "aaa"), nil, nil, "")
	}
	if got := ready(); got != 1 {
		t.Fatalf("%d checks due past the cap, want 1", got)
	}
}

// After a check is taken, the next event starts a new burst with a new minute.
func TestCheckBurstStartsAgainAfterTheCheck(t *testing.T) {
	t.Parallel()

	app, now, ready := burstServer(t)
	app.queueChecks("check_run", "completed", "acme/app", 0, nil, runEvent(t, 7, "aaa"), nil, nil, "")
	*now = now.Add(checkBurstMax)
	if got := ready(); got != 1 {
		t.Fatalf("%d checks due, want 1", got)
	}
	q := app.queue() // the check loop takes the job
	q.mu.Lock()
	delete(q.due, checkKey("acme/app", 7))
	q.mu.Unlock()

	app.queueChecks("check_run", "completed", "acme/app", 0, nil, runEvent(t, 7, "aaa"), nil, nil, "")
	*now = now.Add(checkBurst - time.Second)
	if got := ready(); got != 0 {
		t.Fatalf("%d checks due inside the new burst, want 0", got)
	}
	*now = now.Add(time.Second)
	if got := ready(); got != 1 {
		t.Fatalf("%d checks due after the new burst, want 1", got)
	}
}
