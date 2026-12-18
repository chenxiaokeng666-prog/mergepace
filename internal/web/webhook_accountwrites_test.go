package web

// #3377: the accounts' writes from webhooks are counted in the database,
// so every server copy counts every write and a restart keeps them. Needs
// MERGEPACE_TEST_DATABASE_URL (CI sets it); skipped without it.

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

// sendWrite delivers one new pull request by login to the copy at url.
func sendWrite(t *testing.T, url, login string) {
	t.Helper()
	body := `{"action":"opened","repository":{"full_name":"acme/app","default_branch":"main"},"sender":{"login":"` + login + `"}}`
	if code := deliver(t, url, "pull_request", body, sign("s3cret", body)); code != http.StatusNoContent {
		t.Fatalf("delivery: got %d", code)
	}
}

// Two copies on one database: the writes delivered to each are counted by
// both, a copy started later (a restart) counts them too, and they stop
// counting once they leave the minute.
func TestAccountWritesSharedAcrossCopies(t *testing.T) {
	t.Parallel()

	db := sharedDB(t)
	c := newClock(time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC))
	copyOn := func() (*Server, string) {
		t.Helper()
		app, url, done := issuesApp(t)
		t.Cleanup(done)
		c.set(app)
		app.CountAccountWritesIn(db)
		return app, url
	}
	a, aURL := copyOn()
	b, bURL := copyOn()
	perMin := int(github.WriteHoldShare * github.SecondaryPerMinute)
	for i := 0; i < perMin-1; i++ {
		url := aURL
		if i%2 == 1 {
			url = bURL
		}
		sendWrite(t, url, "Busy-Bot")
	}
	for name, app := range map[string]*Server{"a": a, "b": b} {
		if _, held := app.AccountWritesHeld("busy-bot"); held {
			t.Fatalf("copy %s: held under %d writes a minute", name, perMin)
		}
	}
	sendWrite(t, bURL, "busy-bot")
	for name, app := range map[string]*Server{"a": a, "b": b} {
		if until, held := app.AccountWritesHeld("busy-bot"); !held || !until.After(c.now()) {
			t.Fatalf("copy %s: not held at %d writes a minute across both copies", name, perMin)
		}
		if got := app.hub.writes.Held(c.now()); len(got) != 1 || got["busy-bot"].IsZero() {
			t.Fatalf("copy %s: Held = %v, want busy-bot", name, got)
		}
		if _, held := app.AccountWritesHeld("someone-else"); held {
			t.Fatalf("copy %s: another account is held", name)
		}
	}

	// A copy started now (a restart) counts the writes made before it.
	restarted, _ := copyOn()
	if _, held := restarted.AccountWritesHeld("busy-bot"); !held {
		t.Fatal("after a restart: the writes were forgotten")
	}
	c.add(2 * time.Minute)
	if _, held := restarted.AccountWritesHeld("busy-bot"); held {
		t.Error("still held after the minute")
	}
}

// failingWrites is a database that fails every call.
type failingWrites struct{}

var errWritesDown = errors.New("database down")

func (failingWrites) NoteAccountWrite(context.Context, string, time.Time, int, int) error {
	return errWritesDown
}

func (failingWrites) AccountWritesSince(context.Context, []string, time.Time, int) (map[string][]time.Time, error) {
	return nil, errWritesDown
}

// A database that can't be read holds the account asked about (fail
// closed), even with no write counted.
func TestAccountWritesDatabaseErrorHolds(t *testing.T) {
	t.Parallel()

	app, url, done := issuesApp(t)
	defer done()
	c := newClock(time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)).set(app)
	app.CountAccountWritesIn(failingWrites{})
	if until, held := app.AccountWritesHeld("quiet-bot"); !held || !until.After(c.now()) {
		t.Fatalf("unreadable database: held %v until %v, want held", held, until)
	}
	// A write the database can't save is still served and counted on
	// this copy, and its account is held while the database can't be
	// read.
	sendWrite(t, url, "busy-bot")
	if got := app.hub.writes.Held(c.now()); len(got) != 1 || !got["busy-bot"].After(c.now()) {
		t.Fatalf("unreadable database: Held = %v, want busy-bot (a write kept on this copy)", got)
	}
}
