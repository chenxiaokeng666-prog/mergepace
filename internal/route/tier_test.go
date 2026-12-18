package route

import (
	"context"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mergerule"
)

func TestTaskTier(t *testing.T) {
	cases := []struct {
		name          string
		labels, paths []string
		want          string
	}{
		{"no paths", nil, nil, TierStandard},
		{"code", nil, []string{"internal/web/api.go"}, TierStandard},
		{"docs only", nil, []string{"docs/connector.md", "README.md"}, TierLight},
		{"docs and code", nil, []string{"docs/x.md", "internal/x.go"}, TierStandard},
		{"migration file", nil, []string{"internal/store/migrations/0013_x.sql"}, TierStrong},
		{"migrations dir", nil, []string{"internal/store/migrations/"}, TierStrong},
		{"auth glob", nil, []string{"internal/auth/**"}, TierStrong},
		{"plain directory", nil, []string{"internal/web/"}, TierStandard},
		{"broad glob, floating risky pattern", nil, []string{"internal/**"}, TierStandard},
		{"docs glob stays light", nil, []string{"docs/**"}, TierLight},
		{"web glob", nil, []string{"internal/web/**"}, TierStandard},
		{"workflow", nil, []string{".github/workflows/ci.yml"}, TierStrong},
		{"CLAUDE.md is risky, not docs", nil, []string{"CLAUDE.md"}, TierStrong},
		{"dependency file (#1356)", nil, []string{"go.mod"}, TierStrong},
		{"lockfile in a folder", nil, []string{"web/package-lock.json"}, TierStrong},
		{"container image", nil, []string{"deploy/Dockerfile"}, TierStrong},
		{"environment file", nil, []string{".env.example"}, TierStrong},
		{"code beside a dependency file stays standard", nil, []string{"web/src/**"}, TierStandard},
		// Broad globs fail closed (#1637, #1661).
		{"everything", nil, []string{"**"}, TierStrong},
		{"every file", nil, []string{"**/*"}, TierStrong},
		{"near everything", nil, []string{"**/*.*"}, TierStrong},
		{"near everything, one level", nil, []string{"*/**"}, TierStrong},
		{"bracket for a risky folder", nil, []string{"[.]github/**"}, TierStrong},
		{"wildcard for a risky file", nil, []string{".mergepace.y*"}, TierStrong},
		{"root-level glob", nil, []string{"*.go"}, TierStrong},
		{"anchored at the root", nil, []string{"/**"}, TierStrong},
		{"the root itself", nil, []string{"/"}, TierStrong},
		{"the current folder", nil, []string{"./"}, TierStrong},
		{"anchored risky folder", nil, []string{"/.github/workflows/ci.yml"}, TierStrong},
		{"anchored code glob", nil, []string{"/internal/web/**"}, TierStandard},
		{"anchored docs glob", nil, []string{"/docs/**"}, TierLight},
		{"glob overlapping a risky folder", nil, []string{".github/*/ci.yml"}, TierStrong},
		{"glob reaching a risky folder below", nil, []string{"internal/*/migrations/**"}, TierStrong},
		{"code file glob", nil, []string{"internal/web/*.go"}, TierStandard},
		{"strong label", []string{"agent-ready", "Agent-Strong"}, []string{"docs/x.md"}, TierStrong},
		{"light label", []string{"agent-light"}, []string{"internal/x.go"}, TierLight},
		{"light label never beats a risky path", []string{"agent-light"}, []string{"internal/auth/login.go"}, TierStrong},
		{"strong wins over light", []string{"agent-light", "agent-strong"}, nil, TierStrong},
	}
	for _, c := range cases {
		if got := TaskTier(c.labels, c.paths, mergerule.Sensitive, "", ""); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestTaskTierUsesTheRepositorysList(t *testing.T) {
	risky := append([]string{"internal/web/**"}, mergerule.Sensitive...)
	if got := TaskTier(nil, []string{"internal/web/api.go"}, risky, "", ""); got != TierStrong {
		t.Fatalf("a path the repository's rules name: %q", got)
	}
	if got := TaskTier(nil, []string{"internal/web/api.go"}, mergerule.Sensitive, "", ""); got != TierStandard {
		t.Fatalf("without that rule: %q", got)
	}
	for _, p := range []string{"internal/", "internal/**", "internal", "internal/w*/**", "internal/*", "internal/[w]eb/api.go", "/internal/web/api.go"} {
		if got := TaskTier(nil, []string{p}, risky, "", ""); got != TierStrong {
			t.Errorf("%s could hold the rule's internal/web/**: %q", p, got)
		}
	}
	for _, p := range []string{"internal/route/**", "internal/route/*.go"} {
		if got := TaskTier(nil, []string{p}, risky, "", ""); got != TierStandard {
			t.Errorf("%s can't hold the rule's internal/web/**: %q", p, got)
		}
	}
	// A plain risky file a glob could match (#1637).
	file := append([]string{"config/prod.yml"}, mergerule.Sensitive...)
	if got := TaskTier(nil, []string{"config/*.yml"}, file, "", ""); got != TierStrong {
		t.Errorf("config/*.yml could hold config/prod.yml: %q", got)
	}
}

func TestRouterTiersFromTheRiskyFilesInForce(t *testing.T) {
	f := baseFake()
	f.issues = []github.Issue{{Number: 7, Title: "Web change", Body: "Paths: internal/web/api.go",
		Labels: []github.Label{{Name: "agent-ready"}}}}
	r := newRouter(t, f)
	var risky []string
	r.RiskyPaths = func(context.Context, string) []string { return risky }
	if tier := tierOfNext(t, r); tier != TierStandard {
		t.Fatalf("before the rule: %q", tier)
	}
	// The repository adds a rule for internal/web/**: the cached list is
	// read again, and the task is strong.
	risky = append([]string{"internal/web/**"}, mergerule.Sensitive...)
	if _, err := r.Leases.ReleaseTask("acme/app", "#7"); err != nil {
		t.Fatal(err)
	}
	if tier := tierOfNext(t, r); tier != TierStrong {
		t.Fatalf("after the rule: %q", tier)
	}
}

func tierOfNext(t *testing.T, r *Router) string {
	t.Helper()
	res, err := r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil || res.Task == nil {
		t.Fatalf("next: %+v, %v", res, err)
	}
	return res.Task.Tier
}

func TestNextKeepsAgentsOnTheirTier(t *testing.T) {
	f := baseFake()
	f.issues = []github.Issue{
		{Number: 7, Title: "Auth change", Body: "Paths: internal/auth/login.go"},
		{Number: 8, Title: "Typo", Body: "Paths: docs/x.md"},
	}
	r := newRouter(t, f)
	light := WithMaxTier(context.Background(), TierLight)
	res, err := r.Next(light, "acme/app", "builder-1")
	if err != nil || res.Task == nil || res.Task.Ref != "#8" {
		t.Fatalf("a light agent got: %+v, %v", res, err)
	}
	// Only the strong task is left: the light agent waits.
	res, err = r.Next(light, "acme/app", "builder-2")
	if err != nil || res.Status != Wait || !strings.Contains(res.Reason, "stronger agent") {
		t.Fatalf("a light agent with only a strong task: %+v, %v", res, err)
	}
	// An agent with no tier (not started by Mergepace) gets it, as before.
	res, err = r.Next(context.Background(), "acme/app", "builder-3")
	if err != nil || res.Task == nil || res.Task.Ref != "#7" {
		t.Fatalf("an agent without a tier got: %+v, %v", res, err)
	}
}

func TestTaskTierLabelNames(t *testing.T) {
	// A repository's own names replace the defaults (#485).
	if got := TaskTier([]string{"Big"}, []string{"docs/x.md"}, mergerule.Sensitive, "big", "small"); got != TierStrong {
		t.Fatalf("own strong label: %q", got)
	}
	if got := TaskTier([]string{"small"}, []string{"internal/x.go"}, mergerule.Sensitive, "big", "small"); got != TierLight {
		t.Fatalf("own light label: %q", got)
	}
	// The default names no longer count when the repository named others.
	if got := TaskTier([]string{"agent-light"}, []string{"internal/x.go"}, mergerule.Sensitive, "big", "small"); got != TierStandard {
		t.Fatalf("default light name with own names: %q", got)
	}
	// The light label still never beats a risky path.
	if got := TaskTier([]string{"small"}, []string{"internal/auth/x.go"}, mergerule.Sensitive, "big", "small"); got != TierStrong {
		t.Fatalf("own light label on a risky path: %q", got)
	}
}

func TestRouterReadsTierLabelsFromSettings(t *testing.T) {
	f := baseFake()
	f.issues = []github.Issue{{Number: 7, Title: "Code", Body: "Paths: internal/x.go",
		Labels: []github.Label{{Name: "agent-ready"}, {Name: "big"}}}}
	r := newRouter(t, f)
	if tier := tierOfNext(t, r); tier != TierStandard {
		t.Fatalf("with the default names: %q", tier)
	}
	if _, err := r.Leases.ReleaseTask("acme/app", "#7"); err != nil {
		t.Fatal(err)
	}
	// The repository names "big" its strong label: the cached list is read
	// again and the task is strong.
	r.ConfigFor = func(string) (config.Config, error) {
		c := r.Config
		c.Tasks.StrongLabel = "big"
		return c, nil
	}
	if tier := tierOfNext(t, r); tier != TierStrong {
		t.Fatalf("with big as the strong label: %q", tier)
	}
}

func TestNextTakesOwnTierFirst(t *testing.T) {
	t.Parallel()
	f := baseFake()
	f.issues = []github.Issue{
		{Number: 7, Title: "Light", Body: "Paths: docs/a.md", Labels: []github.Label{{Name: "agent-ready"}, {Name: "agent-light"}}},
		{Number: 8, Title: "Standard", Body: "Paths: internal/x.go"},
		{Number: 9, Title: "Auth change", Body: "Paths: internal/auth/login.go"},
	}
	r := newRouter(t, f)
	// A strong run takes the strong task though it is listed last.
	strong := WithMaxTier(context.Background(), TierStrong)
	res, err := r.Next(strong, "acme/app", "builder-1")
	if err != nil || res.Task == nil || res.Task.Ref != "#9" {
		t.Fatalf("strong run first: %+v, %v", res, err)
	}
	// With no strong task free, it still gets a standard one, then a light one.
	res, err = r.Next(strong, "acme/app", "builder-2")
	if err != nil || res.Task == nil || res.Task.Ref != "#8" {
		t.Fatalf("strong run, no strong task: %+v, %v", res, err)
	}
	res, err = r.Next(strong, "acme/app", "builder-3")
	if err != nil || res.Task == nil || res.Task.Ref != "#7" {
		t.Fatalf("strong run, only light left: %+v, %v", res, err)
	}
}

func TestNextWithoutTierKeepsOrder(t *testing.T) {
	t.Parallel()
	f := baseFake()
	f.issues = []github.Issue{
		{Number: 7, Title: "Standard", Body: "Paths: internal/x.go"},
		{Number: 9, Title: "Auth change", Body: "Paths: internal/auth/login.go"},
	}
	r := newRouter(t, f)
	res, err := r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil || res.Task == nil || res.Task.Ref != "#7" {
		t.Fatalf("run without a start: %+v, %v", res, err)
	}
}
