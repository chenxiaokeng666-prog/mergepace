package web

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/mergepace/mergepace/internal/events"
)

// The activity log calls a fork's pull request a person's, whatever its
// branch (#162).
func TestWebhookLogsAForkAsAPerson(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	repo := `"repository":{"full_name":"acme/app","default_branch":"main"}`
	for _, c := range []struct {
		number int
		head   string
		want   string
	}{
		{21, `"repo":{"full_name":"acme/app"}`, "agent claude/x"},
		{22, `"repo":{"full_name":"mallory/app"}`, "person claude/x"},
		{23, `"repo":null`, "person claude/x"},
	} {
		n := strconv.Itoa(c.number)
		body := `{"action":"opened",` + repo + `,"pull_request":{"number":` + n + `,"state":"open","user":{"login":"octo"},` +
			`"head":{"ref":"claude/x",` + c.head + `},"base":{"ref":"main","repo":{"full_name":"acme/app"}}}}`
		if code := deliver(t, srv.URL, "pull_request", body, sign("s3cret", body)); code != http.StatusNoContent {
			t.Fatalf("#%d: %d", c.number, code)
		}
		var got *events.Event
		for _, e := range app.Events.Recent("acme/app", 100) {
			if e.Kind == events.PROpened && e.PR == c.number {
				got = &e
			}
		}
		if got == nil || got.Detail != c.want {
			t.Errorf("#%d: %+v, want detail %q", c.number, got, c.want)
		}
	}
}

// An agent's pull request names its task in the log: the first "Fixes #N", a
// Mergepace task it fixes, or its branch when it is only part of an issue
// (#2755), so a claim given back after it isn't counted as dropped.
func TestWebhookLogsTheTaskOfAnAgentPullRequest(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	repo := `"repository":{"full_name":"acme/app","default_branch":"main"}`
	for _, c := range []struct {
		number int
		body   string
		want   string
	}{
		{31, "Fixes #7", "#7"},
		{32, "Part of #5", "claude/x"},
		{33, "Fixes mergepace:fix-main", "mergepace:fix-main"},
		{34, "no reference", ""},
	} {
		n := strconv.Itoa(c.number)
		body := `{"action":"opened",` + repo + `,"pull_request":{"number":` + n + `,"state":"open","user":{"login":"octo"},"body":"` + c.body + `",` +
			`"head":{"ref":"claude/x","repo":{"full_name":"acme/app"}},"base":{"ref":"main","repo":{"full_name":"acme/app"}}}}`
		if code := deliver(t, srv.URL, "pull_request", body, sign("s3cret", body)); code != http.StatusNoContent {
			t.Fatalf("#%d: %d", c.number, code)
		}
		var got *events.Event
		for _, e := range app.Events.Recent("acme/app", 100) {
			if e.Kind == events.PROpened && e.PR == c.number {
				got = &e
			}
		}
		if got == nil || got.Task != c.want {
			t.Errorf("#%d: %+v, want task %q", c.number, got, c.want)
		}
	}
}
