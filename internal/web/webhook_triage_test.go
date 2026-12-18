package web

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/events"
)

// With triage on, an issue opened by someone without write access is saved
// once, by its number only (never its text), for the dispatcher; one whose
// author has write access, or whose access can't be told, saves nothing,
// nor does triage off, another action, a pull request, or a delivery too
// old to act on (fail closed).
func TestWebhookSavesTriageAsked(t *testing.T) {
	t.Parallel()
	app, srv := boardServer(t)
	app.Router.Config.Triage = config.TriageOn
	now := time.Now()
	for n, assoc := range map[int]string{
		20: "NONE", 21: "CONTRIBUTOR", 22: "FIRST_TIME_CONTRIBUTOR", 23: "FIRST_TIMER", // no write access
		30: "OWNER", 31: "MEMBER", 32: "COLLABORATOR", 33: "MANNEQUIN", 34: "", 35: "none", // write access, or can't be told
	} {
		deliverOK(t, srv.URL, "issues", outsideIssueHook("opened", n, assoc, "", now))
	}
	deliverOK(t, srv.URL, "issues", outsideIssueHook("opened", 20, "NONE", "", now)) // redelivery
	deliverOK(t, srv.URL, "issues", outsideIssueHook("edited", 40, "NONE", "", now))
	deliverOK(t, srv.URL, "issues", outsideIssueHook("reopened", 41, "NONE", "", now))
	deliverOK(t, srv.URL, "issues", outsideIssueHook("opened", 42, "NONE", `"pull_request":{},`, now))
	deliverOK(t, srv.URL, "issues", outsideIssueHook("opened", 43, "NONE", "", now.Add(-hookRecentFor-time.Hour)))
	got := statsEvents(app, events.TriageAsked)
	d := eventDetails(got)
	slices.Sort(d)
	if want := []string{"#20/0 20", "#21/0 21", "#22/0 22", "#23/0 23"}; !slices.Equal(d, want) {
		t.Fatalf("triage_asked = %q, want %q", d, want)
	}
	for _, e := range got {
		if strings.Contains(e.Detail, "rm -rf") || strings.Contains(e.Detail, "label") {
			t.Fatalf("text kept: %+v", e)
		}
	}

	off, offSrv := boardServer(t) // triage is off by default
	deliverOK(t, offSrv.URL, "issues", outsideIssueHook("opened", 20, "NONE", "", now))
	if got := statsEvents(off, events.TriageAsked); len(got) != 0 {
		t.Fatalf("triage off: %+v", got)
	}
}

// Only the associations that say no write access count as outside.
func TestOutsideAuthor(t *testing.T) {
	t.Parallel()
	for assoc, want := range map[string]bool{
		"NONE": true, "CONTRIBUTOR": true, "FIRST_TIME_CONTRIBUTOR": true, "FIRST_TIMER": true,
		"OWNER": false, "MEMBER": false, "COLLABORATOR": false, "MANNEQUIN": false, "": false, "none": false, "SOMETHING_NEW": false,
	} {
		if got := outsideAuthor(assoc); got != want {
			t.Errorf("outsideAuthor(%q) = %v, want %v", assoc, got, want)
		}
	}
}
