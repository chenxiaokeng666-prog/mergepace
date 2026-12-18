package web

import (
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"
)

// The events that change what Setup shows ask for the repository's rows to
// be checked again; the many that don't, don't.
func TestWebhookEventsAskForSetupChecks(t *testing.T) {
	t.Parallel()

	repo := `"repository":{"full_name":"acme/app","default_branch":"main"}`
	for _, c := range []struct {
		event, body string
		want        []string
	}{
		{"label", `{"action":"deleted",` + repo + `,"label":{"name":"agent-ready"}}`, []string{"acme/app"}},
		{"repository_ruleset", `{"action":"edited",` + repo + `}`, []string{"acme/app"}},
		{"branch_protection_rule", `{"action":"created",` + repo + `}`, []string{"acme/app"}},
		{"meta", `{"action":"deleted",` + repo + `}`, []string{"acme/app"}},
		{"star", `{"action":"created",` + repo + `}`, nil},
	} {
		t.Run(c.event, func(t *testing.T) {
			t.Parallel()
			app, srv := boardServer(t)
			es := &eventSetup{}
			app.Setup = es
			if code := deliver(t, srv.URL, c.event, c.body, sign("s3cret", c.body)); code != http.StatusNoContent {
				t.Fatalf("delivery: %d", code)
			}
			if changed, _ := es.got(); !slices.Equal(changed, c.want) {
				t.Errorf("asked to check %v, want %v", changed, c.want)
			}
		})
	}
}

// An installation event names its repositories; an uninstall asks for
// nothing (the repository is gone).
func TestSetupEventInstallation(t *testing.T) {
	t.Parallel()

	app, _ := boardServer(t)
	es := &eventSetup{}
	app.Setup = es
	app.setupEvent("installation_repositories", &webhookPayload{Action: "added", RepositoriesAdded: []repoRef{{FullName: "acme/a"}, {FullName: "not a repo"}}})
	app.setupEvent("installation", &webhookPayload{Action: "created", Repositories: []repoRef{{FullName: "acme/b"}}})
	app.setupEvent("installation", &webhookPayload{Action: "deleted", Repositories: []repoRef{{FullName: "acme/c"}}})
	if changed, _ := es.got(); !slices.Equal(changed, []string{"acme/a", "acme/b"}) {
		t.Errorf("asked to check %v, want [acme/a acme/b]", changed)
	}
}

// wokenSetup is a Setup source that records the wakes after a long quiet
// (SetupWaker).
type wokenSetup struct {
	eventSetup
	woken []string
}

func (e *wokenSetup) Woken(repo string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.woken = append(e.woken, repo)
}

func (e *wokenSetup) wakes() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.woken)
}

// #5126: a delivery about a repository whose Setup checks stopped after a
// long quiet wakes them, as a page visit does: its pace starts again and
// the rows are checked once. The rest of a burst, and a delivery about a
// repository whose pace runs, wake nothing.
func TestWebhookWakesStoppedSetupChecks(t *testing.T) {
	t.Parallel()
	app, srv := boardServer(t)
	es := &wokenSetup{}
	app.Setup = es
	var mu sync.Mutex
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	app.SetupPace("acme/app") // first seen now
	app.SetupPace("acme/busy")
	mu.Lock()
	now = now.Add(8 * 24 * time.Hour)
	mu.Unlock()
	if _, stopped := app.SetupPace("acme/app"); !stopped {
		t.Fatal("a week quiet: not stopped")
	}
	app.noteRepoActive("acme/busy")

	body := func(repo string) string {
		return `{"action":"created","repository":{"full_name":"` + repo + `","default_branch":"main"}}`
	}
	for range 3 {
		deliverOK(t, srv.URL, "star", body("acme/app"))
	}
	deliverOK(t, srv.URL, "star", body("acme/busy"))
	if got := es.wakes(); !slices.Equal(got, []string{"acme/app"}) {
		t.Fatalf("woken %v, want acme/app once", got)
	}
	if _, stopped := app.SetupPace("acme/app"); stopped {
		t.Error("the delivery didn't start the pace again")
	}
	if changed, opened := es.got(); len(changed)+len(opened) != 0 {
		t.Errorf("a star asked for checks %v, opened %v; only the wake checks", changed, opened)
	}
}

var _ SetupWaker = (*wokenSetup)(nil)
