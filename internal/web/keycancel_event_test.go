package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/events"
)

// keyCancelledEvents is the token_cancelled events logged for repo.
func keyCancelledEvents(app *Server, repo string) []events.Event {
	var out []events.Event
	for _, e := range app.Events.Recent(repo, 100) {
		if e.Kind == events.TokenCancelled {
			out = append(out, e)
		}
	}
	return out
}

// Cancelling one key logs one token_cancelled event for each repository the
// key covered, with the key's role in plain words and nothing of the key.
func TestCancelTokenLogsEventPerRepo(t *testing.T) {
	t.Parallel()

	app, srv := tokenServer(t)
	now := time.Now()
	_, c, _ := app.Tokens.Make("acme/app", "", now)
	c.Role, c.Repos = "builder", []string{"acme/app", "acme/other"}
	if err := app.Issued.Add(c, now); err != nil {
		t.Fatal(err)
	}
	code, _ := tokenForm(t, http.DefaultClient, srv.URL+"/connect/tokens/cancel", "", url.Values{"token": {c.Nonce}})
	if code != http.StatusOK {
		t.Fatalf("cancel: %d", code)
	}
	for _, repo := range c.Repos {
		got := keyCancelledEvents(app, repo)
		if len(got) != 1 {
			t.Fatalf("%s: %d events, want 1: %+v", repo, len(got), got)
		}
		if got[0].Detail != "builder access key" || got[0].Agent == "" {
			t.Errorf("%s: %+v", repo, got[0])
		}
		if strings.Contains(got[0].Detail, c.Nonce) || strings.Contains(got[0].Detail, agenttoken.Prefix) {
			t.Errorf("the detail holds part of the key: %q", got[0].Detail)
		}
	}
	// Cancelling it again is refused and logs nothing more.
	tokenForm(t, http.DefaultClient, srv.URL+"/connect/tokens/cancel", "", url.Values{"token": {c.Nonce}})
	if n := len(keyCancelledEvents(app, "acme/app")); n != 1 {
		t.Fatalf("a second cancel logged: %d events", n)
	}
}

// A cancel that is refused or fails logs nothing.
func TestCancelTokenFailureLogsNoEvent(t *testing.T) {
	t.Parallel()

	app, srv := tokenServer(t)
	now := time.Now()
	_, c, _ := app.Tokens.Make("acme/app", "", now)
	if err := app.Issued.Add(c, now); err != nil {
		t.Fatal(err)
	}
	if code, _ := tokenForm(t, http.DefaultClient, srv.URL+"/connect/tokens/cancel", "", url.Values{"token": {"nope"}}); code != http.StatusNotFound {
		t.Fatalf("unknown key: %d", code)
	}
	if err := app.Issued.UseBackend(t.Context(), keysDown{}, now); err != nil {
		t.Fatal(err)
	}
	if code, _ := tokenForm(t, http.DefaultClient, srv.URL+"/connect/tokens/cancel", "", url.Values{"token": {c.Nonce}}); code != http.StatusServiceUnavailable {
		t.Fatalf("database down: %d", code)
	}
	if got := keyCancelledEvents(app, "acme/app"); len(got) != 0 {
		t.Fatalf("events after a failed cancel: %+v", got)
	}
}

// The Report's sentence for the event.
func TestTokenCancelledSentence(t *testing.T) {
	t.Parallel()

	got := eventText(events.Event{Kind: events.TokenCancelled, Agent: "octo", Detail: "builder access key"})
	if got != "octo cancelled a builder access key" {
		t.Fatalf("got %q", got)
	}
}
