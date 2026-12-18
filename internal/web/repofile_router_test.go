package web

import (
	"slices"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

// #6598: a repository's own .mergepace.yml turns hand-off pull requests on
// and adds agent authors to the router's settings; a failed read adds
// nothing.
func TestRepoFileSettingsReachTheRouter(t *testing.T) {
	t.Parallel()
	app, files, _, _, clock := startEventApp(t)
	files.set("h1", "handoff:\n  open_pull_request: true\nagents:\n  authors: [octo-owner]\n", true)
	var base config.Config
	base.Agents.Authors = []string{"team"}
	got := app.RepoFileSettings("acme/app", base)
	if !got.Handoff.OpenPullRequest || !slices.Equal(got.Agents.Authors, []string{"team", "octo-owner"}) {
		t.Fatalf("from the file: open %v authors %v", got.Handoff.OpenPullRequest, got.Agents.Authors)
	}
	if base.Handoff.OpenPullRequest || len(base.Agents.Authors) != 1 {
		t.Fatal("the settings passed in were changed")
	}
	*clock = clock.Add(statusIssueFresh + time.Minute)
	files.mu.Lock()
	files.down = true
	files.mu.Unlock()
	if got := app.RepoFileSettings("acme/app", base); got.Handoff.OpenPullRequest || len(got.Agents.Authors) != 1 {
		t.Errorf("a failed read turned something on: %v %v", got.Handoff.OpenPullRequest, got.Agents.Authors)
	}
	var none *Server
	if got := none.RepoFileSettings("acme/app", base); got.Handoff.OpenPullRequest {
		t.Error("no server turned hand-off on")
	}
}

// The router's settings carry the file's (route.Router.RepoFile), so the
// hand-off check reads it.
func TestHandoffOpenFromRepositoryFile(t *testing.T) {
	t.Parallel()
	app, files, _, _, _ := startEventApp(t)
	if app.Router == nil {
		t.Skip("no router in this test server")
	}
	files.set("h1", "handoff:\n  open_pull_request: true\n", true)
	app.Router.RepoFile = app.RepoFileSettings
	if !app.handoffOpenOn("acme/app") {
		t.Fatal("handoff.open_pull_request in the repository's file: still off")
	}
}
