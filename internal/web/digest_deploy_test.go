package web

import (
	"context"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/deploy"
	"github.com/mergepace/mergepace/internal/digest"
)

// The deploy line comes from the saved deploy fact: live, or how long it
// has been missing since its CI passed; left out when there is no fact,
// nothing was read yet, or no deploy was ever seen; unread when the fact
// can't be read.
func TestDigestDeploy(t *testing.T) {
	t.Parallel()
	_, app, _, _, _, _ := digestSite(t)
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	facts := &deployFacts{}
	app.Deploys = facts
	ctx := context.Background()
	state := func() (*digest.Deploy, bool) { return app.deployState(ctx, "acme/app", now) }
	if dp, ok := state(); dp != nil || !ok {
		t.Errorf("no fact: %+v, %v; want left out", dp, ok)
	}
	save := func(f deploy.Fact) {
		f.Repo, f.Commit = "acme/app", "abc1234"
		_ = facts.SaveDeployFact(ctx, f)
	}
	save(deploy.Fact{First: now.Add(-3 * time.Hour)})
	if dp, _ := state(); dp != nil {
		t.Errorf("never read: %+v, want left out", dp)
	}
	save(deploy.Fact{First: now.Add(-3 * time.Hour), Checked: now})
	if dp, _ := state(); dp != nil {
		t.Errorf("no deploy ever seen: %+v, want left out", dp)
	}
	save(deploy.Fact{First: now.Add(-3 * time.Hour), CIPassed: now.Add(-2 * time.Hour), LastDeploy: now.Add(-24 * time.Hour), Checked: now})
	if dp, _ := state(); dp == nil || dp.Live || dp.Minutes != 120 || dp.Words() != "not deployed for 2 h" {
		t.Errorf("missing: %+v, want 2 h since its CI passed", dp)
	}
	save(deploy.Fact{First: now.Add(-90 * time.Minute), LastDeploy: now.Add(-24 * time.Hour), Checked: now})
	if dp, _ := state(); dp == nil || dp.Minutes != 90 {
		t.Errorf("CI not passed: %+v, want 90 min since it became the newest", dp)
	}
	save(deploy.Fact{First: now.Add(-3 * time.Hour), Deployed: true, DeployedAt: now.Add(-time.Hour), Checked: now})
	if dp, _ := state(); dp == nil || !dp.Live {
		t.Errorf("deployed: %+v, want live", dp)
	}
	f := app.digestFacts(ctx, "acme/app", now.Add(-24*time.Hour), now, true, false)
	if f.Deploy == nil || !f.Deploy.Live {
		t.Errorf("facts: deploy %+v", f.Deploy)
	}
	app.Deploys = &failingDeploys{}
	f = app.digestFacts(ctx, "acme/app", now.Add(-24*time.Hour), now, true, false)
	if f.Deploy != nil || !slices.Contains(f.Unread, "deploy") {
		t.Errorf("unreadable: deploy %+v, unread %v", f.Deploy, f.Unread)
	}
}

type failingDeploys struct{ deployFacts }

func (*failingDeploys) DeployFact(context.Context, string) (deploy.Fact, bool, error) {
	return deploy.Fact{}, false, io.ErrUnexpectedEOF
}
