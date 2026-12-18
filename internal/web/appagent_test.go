package web

import (
	"context"
	"testing"

	"github.com/mergepace/mergepace/internal/events"
)

// A pull request written by Mergepace's own App is a listed agent's,
// without anyone adding the App's account to agents.authors, only when
// Mergepace opened it itself for a hand-off (#6510): any other App pull
// request, a revert, a setup change on a mergepace/ branch, another
// repository's or another number's record, another app's and any with no
// App known stay a person's (fail closed).
func TestMergeListsTheAppsOwnPullRequests(t *testing.T) {
	t.Parallel()

	_, app, h := mergeSite(t)
	app.appLogin = func(context.Context) string { return "mergepace-app[bot]" }
	set := func(ref, author string) {
		h.mu.Lock()
		h.ref, h.author = ref, author
		h.mu.Unlock()
	}
	listed := func() bool { t.Helper(); return listedPull42(t, app) }
	set("feat/12-a-thing", "Mergepace-App[bot]")
	if listed() {
		t.Fatal("an App pull request from a branch no worker was given a token for counts as a listed agent's")
	}
	set("revert-41-feat/12-a-thing", "mergepace-app[bot]")
	if listed() {
		t.Fatal("the App's revert counts as a listed agent's")
	}
	app.Events.Add(events.Event{Repo: "acme/other", Kind: events.HandoffPROpened, PR: 42, Task: "#12", Detail: "feat/12-a-thing"})
	app.Events.Add(events.Event{Repo: "acme/app", Kind: events.HandoffPROpened, PR: 41, Task: "#12", Detail: "feat/12-a-thing"})
	set("feat/12-a-thing", "Mergepace-App[bot]")
	if listed() {
		t.Fatal("another repository's or another pull request's hand-off counts here")
	}
	app.Events.Add(events.Event{Repo: "acme/app", Kind: events.HandoffPROpened, PR: 42, Task: "#12", Detail: "feat/12-a-thing"})
	if !listed() {
		t.Fatal("the hand-off pull request Mergepace opened isn't a listed agent's")
	}
	set("feat/12-other", "Mergepace-App[bot]")
	if listed() {
		t.Fatal("the hand-off's number from another branch counts")
	}
	app.Events.Add(events.Event{Repo: "acme/app", Kind: events.HandoffPROpened, PR: 42, Task: "#13", Detail: "mergepace/usage-report"})
	set("mergepace/usage-report", "mergepace-app[bot]")
	if listed() {
		t.Fatal("a setup change on a mergepace/ branch counts as a listed agent's")
	}
	set("feat/12-a-thing", "helper[bot]")
	if listed() {
		t.Fatal("another app's account counts as Mergepace's own")
	}
	set("feat/12-a-thing", "mergepace-app[bot]")
	app.appLogin = func(context.Context) string { return "" }
	if listed() {
		t.Fatal("with no App account known, the pull request counts as a listed agent's")
	}
}

// listedPull42 is whether the merge check counts acme/app's pull request 42
// as a listed agent's, read afresh.
func listedPull42(t *testing.T, app *Server) bool {
	t.Helper()
	app.forgetMerge("acme/app")
	app.forgetPR("acme/app", 42)
	_, _, who, err := app.prFactsListed(context.Background(), "acme/app", 42)
	if err != nil {
		t.Fatal(err)
	}
	return who.listed
}
