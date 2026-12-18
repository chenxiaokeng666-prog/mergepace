package web

import (
	"net/http/httptest"
	"testing"
)

// Opening a repository's pages notes the visit for the dispatcher (#4515);
// an invalid name notes nothing.
func TestRememberRepoNotesTheVisit(t *testing.T) {
	t.Parallel()
	app := &Server{}
	var visited []string
	app.Launch.Visited = func(repo string) { visited = append(visited, repo) }
	r := httptest.NewRequest("GET", "/r/acme/app", nil)
	app.rememberRepo(httptest.NewRecorder(), r, "acme/app")
	app.rememberRepo(httptest.NewRecorder(), r, "not a repo")
	if len(visited) != 1 || visited[0] != "acme/app" {
		t.Fatalf("visits = %v, want [acme/app]", visited)
	}
	(&Server{}).rememberRepo(httptest.NewRecorder(), r, "acme/app") // no dispatcher: fine
}
