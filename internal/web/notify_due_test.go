package web

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/notify"
)

func notifyDueRuns(t *testing.T, app *Server) int {
	t.Helper()
	rep, err := app.Due.RunDue(context.Background(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range rep.Ran {
		if r.Job == notifyJobName {
			n++
		}
	}
	return n
}

// followedMainRed has octo follow #42 and records a main_red event after
// the watch started: one notification waits to be made.
func followedMainRed(t *testing.T) (*Server, *notify.Memory, *notifyWatch) {
	t.Helper()
	srv, app, c, st := notifySite(t)
	get(t, c, srv.URL+"/r/acme/app/today") // octo is seen
	w := newNotifyWatch(time.Now())
	if code, _ := pressFollow(t, c, srv.URL, "follow", "42"); code != http.StatusSeeOther {
		t.Fatalf("follow: %d", code)
	}
	clockAdvances()
	app.Events.Add(events.Event{Repo: "acme/app", Kind: events.MainRed, Detail: "c2"})
	// The visit above starts page work that reads the server's mode; callers
	// then switch it, so let that work end first (a race on main otherwise).
	settleBackground(t, app)
	return app, st, w
}

func notifyCount(t *testing.T, st *notify.Memory) int {
	t.Helper()
	items, err := st.Items(context.Background(), 1, time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	return len(items)
}

// #4914: in requests mode the notifications watch is a server-wide due-work
// job. With a clock that never moves, nothing is delivered until the job
// runs, and it is not due again until its next time.
func TestNotificationsAsDueWork(t *testing.T) {
	t.Parallel()
	app, st, w := followedMainRed(t)
	app.Background = duework.Requests
	testDue(t, app)
	app.registerNotifyJob(w)
	if notifyCount(t, st) != 0 {
		t.Fatal("notified before the job ran")
	}
	if n := notifyDueRuns(t, app); n != 1 || notifyCount(t, st) != 1 {
		t.Fatalf("first run: %d runs, %d notifications, want 1 and 1", n, notifyCount(t, st))
	}
	if n := notifyDueRuns(t, app); n != 0 {
		t.Fatalf("nothing due ran %d times", n)
	}
}

// #4914: two server copies on one database run due work at once: the
// watch runs once per due time, and the person has one notification.
func TestNotificationsDueTwoCopies(t *testing.T) {
	t.Parallel()
	a, st, w := followedMainRed(t)
	_, b, _, _ := notifySite(t)
	b.Notify, b.Events = st, a.Events
	url := sharedURL(t)
	for i, app := range []*Server{a, b} {
		due, err := duework.New(openShared(t, url), duework.Options{Holder: "copy-" + string(rune('a'+i)), Now: func() time.Time { return tickNow }, Log: a.Log})
		if err != nil {
			t.Fatal(err)
		}
		app.Background = duework.Requests
		if err := app.UseDueWork(due); err != nil {
			t.Fatal(err)
		}
	}
	a.registerNotifyJob(w)
	b.registerNotifyJob(newNotifyWatch(w.start))
	var wg sync.WaitGroup
	ran := make([]int, 2)
	for i, app := range []*Server{a, b} {
		wg.Add(1)
		go func() { defer wg.Done(); ran[i] = notifyDueRuns(t, app) }()
	}
	wg.Wait()
	if ran[0]+ran[1] != 1 || notifyCount(t, st) != 1 {
		t.Fatalf("runs %v, %d notifications, want one run and one notification", ran, notifyCount(t, st))
	}
}
