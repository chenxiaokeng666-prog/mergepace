package web

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/orglimits"
)

// betaCapDB is the organizations' places with the day's cap on new
// organizations reached: an organization with no place yet is refused as
// store.DB.TakeOnRepo refuses it; one already known is served.
type betaCapDB struct{ *orgReposDB }

func (d betaCapDB) known(repo string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	org := orglimits.OrgOf(repo)
	for r := range d.taken {
		if strings.EqualFold(orglimits.OrgOf(r), org) {
			return true
		}
	}
	return false
}

func (d betaCapDB) full(repo string) error {
	return &orglimits.FullError{Org: orglimits.OrgOf(repo), Kind: orglimits.NewOrgsPerDay, Cap: 10}
}

func (d betaCapDB) TakeOnRepo(ctx context.Context, repo string, now time.Time, delivered bool) (bool, error) {
	if !d.known(repo) {
		return false, d.full(repo)
	}
	return d.orgReposDB.TakeOnRepo(ctx, repo, now, delivered)
}

func (d betaCapDB) CheckRepoAt(ctx context.Context, repo string, now time.Time) (bool, error) {
	if !d.known(repo) {
		return false, d.full(repo)
	}
	return d.orgReposDB.CheckRepoAt(ctx, repo, now)
}

// #1212: once the day's new organizations are in, a new organization is
// told "The beta is full today, try tomorrow." and gets nothing: its
// webhook records and starts nothing, and no agent is started for it. An
// organization already in keeps working.
func TestBetaFullRefusedOrganizationGetsNothing(t *testing.T) {
	t.Parallel()
	app, srv := tokenServer(t)
	app.WebhookSecret = "s3cret"
	db := betaCapDB{newOrgReposDB(10, "acme/one")}
	app.Launch.Store = db

	body := `{"action":"opened","repository":{"full_name":"newco/app","default_branch":"main"},"pull_request":{"number":3}}`
	if code := deliver(t, srv.URL, "pull_request", body, sign("s3cret", body)); code != http.StatusForbidden {
		t.Fatalf("delivery for a new organization: %d", code)
	}
	if db.known("newco/app") {
		t.Fatal("the refused organization was recorded")
	}
	// No agent is started for it: it has no facts, so there is nothing to decide on.
	f, err := app.repoFacts(context.Background(), "newco/app", false)
	if err != nil || !reflect.DeepEqual(f, dispatch.RepoFacts{Repo: "newco/app"}) {
		t.Fatalf("repoFacts for a refused organization: %+v, %v", f, err)
	}
	if d := dispatch.Decide(dispatch.Facts{Now: time.Now(), RepoFacts: f, StartFacts: watchStartFacts(f)}); len(d.Starts) != 0 {
		t.Fatalf("starts for a refused organization: %+v", d.Starts)
	}
	if code, msg := app.checkOrgRepo(context.Background(), "newco/app"); code != http.StatusForbidden || msg != orglimits.BetaFullText {
		t.Fatalf("checkOrgRepo: %d %q", code, msg)
	}
	// An organization already in is never refused by the cap.
	if code, msg := app.takeOnRepo(context.Background(), "acme/two"); code != 0 {
		t.Fatalf("a known organization: %d %q", code, msg)
	}
}
