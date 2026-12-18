package web

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/deploy"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/team"
)

// The QA tester's address is qa_url, else the deploy fact's https address,
// else none; it is read from the saved fact only (the Server here has no
// code host, router or settings to call), and a deploy fact's address that
// isn't plain https is never used.
func TestQAAddressOf(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	facts := &deployFacts{}
	app := &Server{Deploys: facts}
	ctx := context.Background()
	cfg := config.Default()
	if addr, when, err := app.qaAddressOf(ctx, "acme/app", cfg); err != nil || addr != "" || !when.IsZero() {
		t.Fatalf("no fact: %q %v %v", addr, when, err)
	}
	_ = facts.SaveDeployFact(ctx, deploy.Fact{Repo: "acme/app", Deployed: true, DeployedAt: at, URL: "https://staging.example.com/"})
	if addr, when, _ := app.qaAddressOf(ctx, "acme/app", cfg); addr != "https://staging.example.com/" || !when.Equal(at) {
		t.Fatalf("the deploy's address: %q %v", addr, when)
	}
	cfg.QAURL = "https://qa.example.com/"
	if addr, _, _ := app.qaAddressOf(ctx, "acme/app", cfg); addr != "https://qa.example.com/" {
		t.Fatalf("qa_url wins: %q", addr)
	}
	_ = facts.SaveDeployFact(ctx, deploy.Fact{Repo: "acme/app", Deployed: false, DeployedAt: at, URL: "http://plain.example.com/"})
	if addr, when, _ := app.qaAddressOf(ctx, "acme/app", config.Default()); addr != "" || !when.IsZero() {
		t.Fatalf("an undeployed fact with a plain http address: %q %v", addr, when)
	}
}

// While the QA tester is on, "What this repository needs" says so when
// there is no address (the one next action) or no agent for the role, and
// is quiet when qa is off.
func TestQAMissing(t *testing.T) {
	t.Parallel()
	app := &Server{Deploys: &deployFacts{}}
	ctx := context.Background()
	cfg := config.Default()
	if got := app.qaMissing(ctx, "acme/app", cfg, nil); len(got) != 0 {
		t.Fatalf("qa off: %+v", got)
	}
	cfg.QA = config.QAAfterDeploy
	got := app.qaMissing(ctx, "acme/app", cfg, nil)
	if len(got) != 2 || !strings.HasPrefix(got[0].Text, "Add the app's address") || !strings.HasPrefix(got[1].Text, "QA tester") {
		t.Fatalf("on with nothing: %+v", got)
	}
	cfg.QAURL = "https://staging.example.com/"
	qa := launcher.Launcher{ID: "q", Repo: "acme/app", Kind: "claude_code", Role: launcher.RoleQA, RunsAs: "octo"}
	if got := app.qaMissing(ctx, "acme/app", cfg, []launcher.Launcher{qa}); len(got) != 0 {
		t.Fatalf("an address and an agent: %+v", got)
	}
	if got := teamCost(team.FullTeam, cfg); !slices.Contains(got, "QA tester: one start after each deploy, at most 1 at a time.") {
		t.Fatalf("the cost doesn't show the QA tester: %v", got)
	}
}

// after_deploy: a deploy that was already tested stays tested once its QA
// start is older than the usual lookback, and a deploy with no start since
// is still new; daily keeps the short lookback.
func TestQAFactsAfterDeployLookback(t *testing.T) {
	t.Parallel()
	const repo = "acme/app"
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	deployedAt := now.Add(-5 * 24 * time.Hour)
	tested := deployedAt.Add(time.Minute)
	for _, c := range []struct {
		name  string
		level string
		start bool
		want  time.Time
	}{
		{"after_deploy finds the old start", config.QAAfterDeploy, true, tested},
		{"after_deploy with no start since the deploy", config.QAAfterDeploy, false, time.Time{}},
		{"daily keeps the short lookback", config.QADaily, true, time.Time{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			db := &fakeLaunchers{saved: map[string]launcher.Launcher{}}
			if c.start {
				db.starts = []launcher.Start{{Repo: repo, ID: "s-qa", Role: launcher.RoleQA, Rule: string(dispatch.RuleQA), At: tested, Result: launcher.ResultSent}}
			}
			facts := &deployFacts{}
			_ = facts.SaveDeployFact(context.Background(), deploy.Fact{Repo: repo, Deployed: true, DeployedAt: deployedAt})
			app := &Server{Deploys: facts, Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler)}
			app.Launch.Store = db
			cfg := config.Default()
			cfg.QA = c.level
			cfg.QAURL = "https://qa.example.com/"
			var f dispatch.RepoFacts
			f.QALevel = c.level
			app.qaFacts(context.Background(), repo, &f, cfg)
			if f.QAUnread || !f.QALast.Equal(c.want) {
				t.Fatalf("QALast %v unread %v, want %v", f.QALast, f.QAUnread, c.want)
			}
		})
	}
}
