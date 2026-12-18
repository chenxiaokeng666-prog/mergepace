package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/store"
)

// keepLevels keeps repo's settings in force as the server keeps them after
// a read, with the given values.
func keepLevels(app *Server, repo string, vals map[levels.Setting]any) {
	r := store.Repository{Host: "github.com", RepoID: "id-" + repo}
	app.levels.mu.Lock()
	app.levels.ownerCache().Put(strings.ToLower(repo), levelsOwner{repo: r, at: time.Now()})
	app.levels.mu.Unlock()
	eff := levels.Effective{Settings: map[levels.Setting]levels.Resolved{}}
	for s, v := range vals {
		eff.Settings[s] = levels.Resolved{Setting: s, Set: true, Value: v}
	}
	app.levels.cache.Put(store.RepoKey(r.Host, r.RepoID), levelsRead{eff: eff}, 1, app.levels.cache.Generation())
}

// Most waiting workers (#6042) and Most open tasks come from the
// repository's settings in force; what isn't kept, or can't be used, keeps
// today's 100 and 1,000 (0 here).
func TestRepoLimitsFromLevels(t *testing.T) {
	t.Parallel()
	app, _, _ := workHubServer(t)
	if app.repoWaitingMax("acme/app") != 0 || app.RepoOpenTasksMax("acme/app") != 0 {
		t.Fatal("nothing kept must give today's limits")
	}
	keepLevels(app, "acme/app", map[levels.Setting]any{levels.MaxWaiting: 3, levels.MaxOpenTasks: 2})
	keepLevels(app, "acme/bad", map[levels.Setting]any{levels.MaxWaiting: 0, levels.MaxOpenTasks: 20000})
	keepLevels(app, "acme/text", map[levels.Setting]any{levels.MaxWaiting: "9", levels.MaxOpenTasks: "9"})
	for repo, want := range map[string][2]int{"acme/app": {3, 2}, "Acme/App": {3, 2}, "acme/bad": {0, 0}, "acme/text": {0, 0}, "acme/other": {0, 0}} {
		if got := [2]int{app.repoWaitingMax(repo), app.RepoOpenTasksMax(repo)}; got != want {
			t.Errorf("%s: waiting and open tasks %v, want %v", repo, got, want)
		}
	}
	app.hub.repoSlots = app.repoWaitingMax
	if got, def := app.hub.perRepoSlots("acme/app"), app.hub.perRepoSlots("acme/other"); got != 3 || def != 100 {
		t.Errorf("slots: acme/app %d, acme/other %d, want 3 and 100", got, def)
	}
}

// A repository set to 3 waiting workers answers the fourth slot with 429 and
// Retry-After, as at the default of 100.
func TestRepoWaitingMaxAnswers429(t *testing.T) {
	t.Parallel()
	app, srv, _ := workHubServer(t)
	keepLevels(app, "acme/app", map[levels.Setting]any{levels.MaxWaiting: 3})
	app.hub.repoSlots = app.repoWaitingMax
	h := &app.hub
	h.mu.Lock()
	h.init()
	for i := range 3 {
		h.add(&waiter{key: agenttoken.Claims{Nonce: fmt.Sprint("k", i)}, repos: map[string]bool{"acme/app": true}, got: make(chan *offer, 1)})
	}
	h.mu.Unlock()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/work/wait", nil)
	req.Header.Set("Authorization", "Bearer "+orgWorker(t, app, "acme/app"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "60" || !strings.HasPrefix(fmt.Sprint(out["error"]), "3 worker slots already wait for acme/app") {
		t.Fatalf("over the repository's number: %d, Retry-After %q, %v", resp.StatusCode, resp.Header.Get("Retry-After"), out["error"])
	}
}

// WorkerKind wires the work hub to the repository's setting.
func TestWorkerKindWiresRepoSlots(t *testing.T) {
	t.Parallel()
	app, _, _ := workHubServer(t)
	t.Cleanup(app.StopWaits)
	app.WorkerKind()
	keepLevels(app, "acme/app", map[levels.Setting]any{levels.MaxWaiting: 7})
	if got := app.hub.perRepoSlots("acme/app"); got != 7 {
		t.Errorf("perRepoSlots = %d, want 7", got)
	}
}
