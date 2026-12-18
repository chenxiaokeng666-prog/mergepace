package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The old Overview address sends people to Today, keeping the query, so
// links in notifications, bookmarks and docs keep working (#3272).
func TestOverviewAddressRedirectsToToday(t *testing.T) {
	t.Parallel()

	_, srv := boardServer(t)
	for from, to := range map[string]string{
		"/r/acme/app":                   "/r/acme/app/today",
		"/r/acme/app?show=merged":       "/r/acme/app/today?show=merged",
		"/r/acme/app?agents=open#agent": "/r/acme/app/today?agents=open",
	} {
		resp, err := noFollow().Get(srv.URL + from)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != to {
			t.Errorf("%s: %d to %q, want 302 to %q", from, resp.StatusCode, resp.Header.Get("Location"), to)
		}
	}
}

// The first tab reads Today and is the current one on its own address; the
// page keeps the design's order: the answer, Needs you, Working now, Up
// next, Pull requests on their way, This week, More.
func TestTodayTabAndOrder(t *testing.T) {
	t.Parallel()

	_, srv := boardServer(t)
	_, page := get(t, noFollow(), srv.URL+"/r/acme/app/today")
	if !strings.Contains(page, `<a href="/r/acme/app/today" aria-current="page">Today</a>`) || strings.Contains(page, ">Overview</a>") {
		t.Errorf("the first tab isn't Today:\n%s", page)
	}
	_, live := get(t, noFollow(), srv.URL+"/r/acme/app/live")
	inOrder(t, live, `id="waiting-title"`, "Working now", "Up next", `id="prs-title"`)
	inOrder(t, page, `class="card status-line"`, `id="live"`, `id="week-title"`, `id="more"`)
}

// A time written as "N minutes ago" is drawn as <time data-ago> so app.js
// keeps it current, and the words come from agoText (#4134).
func TestLocalTimesDrawsAgoMarksAsLiveTimes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	got := string(localTimes("Started "+agoMark(now.Add(-33*time.Minute), now)+" · 2 h left <b>", now))
	want := `Started <time datetime="2026-11-24T11:27:00Z" data-ago>33 minutes ago</time> · 2 h left &lt;b&gt;`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := string(localTimes("not a timex", now)); strings.Contains(got, "<time") {
		t.Errorf("a forged mark became a time: %s", got)
	}
}

var agoTimeTags = regexp.MustCompile(`<time datetime="[^"]*" data-ago>|</time>`)

// withoutAgoTimes is a page with its live times as plain words, so a test
// can read "25 minutes ago" as a person does.
func withoutAgoTimes(page string) string { return agoTimeTags.ReplaceAllString(page, "") }
