package web

import (
	"io"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/ghapp"
)

// checkSite is mergeSite with the GitHub App (id 99) and a GitHub that may
// already hold one of our check runs on abc123 with the given status and
// conclusion (status "" means none). It plays a server that just started:
// nothing posted yet in memory.
func checkSite(t *testing.T, status, conclusion string) (*Server, *prHost) {
	t.Helper()
	_, app, h := mergeSite(t)
	key := testAppKey(t)
	app.App = ghapp.New(99, key, "http://unused.invalid")
	gh := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/app/commits/abc123/check-runs" && r.URL.Query().Get("check_name") != "" {
			h.mu.Lock()
			ours := h.ours
			h.mu.Unlock()
			switch {
			case ours && status == "":
				// Posted during this test: the fake's run, verdict unknown.
				io.WriteString(w, `{"check_runs":[{"id":77,"status":"in_progress","app":{"id":99}}]}`)
			case status != "":
				c := "null"
				if conclusion != "" {
					c = `"` + conclusion + `"`
				}
				io.WriteString(w, `{"check_runs":[{"id":77,"status":"`+status+`","conclusion":`+c+`,"app":{"id":99}}]}`)
			default:
				io.WriteString(w, `{"check_runs":[]}`)
			}
			return
		}
		h.serve(w, r)
	}))
	t.Cleanup(gh.Close)
	app.GitHub.BaseURL = gh.URL
	return app, h
}

// checkEvents lists the merge check events logged for acme/app#42.
func checkEvents(app *Server) []string {
	var out []string
	for _, e := range app.Events.Recent("acme/app", 100) {
		if e.Kind == events.MergeCheck && e.PR == 42 {
			out = append(out, e.Detail)
		}
	}
	return out
}

// waitLookups waits until no commit lookup (queueCommitChecks) runs: it
// takes every lookup slot, which a lookup gives back last, then frees them.
func waitLookups(t *testing.T, app *Server) {
	t.Helper()
	q := app.queue()
	for range cap(q.lookups) {
		select {
		case q.lookups <- struct{}{}:
		case <-time.After(30 * time.Second):
			t.Fatal("a commit lookup never ended")
		}
	}
	for range cap(q.lookups) {
		<-q.lookups
	}
}

// commitSite is checkSite whose GitHub finds pull request #42 open on
// commit c1 (counting the lookups) and sends headers with remaining of
// 5000 calls left, when remaining isn't "". The server's clock is fake:
// move it with the returned func.
func commitSite(t *testing.T, remaining string) (app *Server, lookups func() int, move func(time.Duration)) {
	t.Helper()
	app, _ = checkSite(t, "", "")
	var n atomic.Int32
	reset := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	gh := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if remaining != "" {
			w.Header().Set("X-RateLimit-Limit", "5000")
			w.Header().Set("X-RateLimit-Remaining", remaining)
			w.Header().Set("X-RateLimit-Reset", reset)
		}
		if r.URL.Path == "/repos/acme/app/commits/c1/pulls" {
			n.Add(1)
			io.WriteString(w, `[{"number":42,"state":"open","head":{"sha":"c1"}}]`)
			return
		}
		io.WriteString(w, `[]`)
	}))
	t.Cleanup(gh.Close)
	app.GitHub.BaseURL = gh.URL
	var mu sync.Mutex
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	move = func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(d)
	}
	return app, func() int { return int(n.Load()) }, move
}

// queuedPR reports whether acme/app#pr waits for a check, and empties the
// queue.
func queuedPR(app *Server, pr int) bool {
	q := app.queue()
	q.mu.Lock()
	defer q.mu.Unlock()
	_, ok := q.due[checkKey("acme/app", pr)]
	clear(q.due)
	return ok
}
