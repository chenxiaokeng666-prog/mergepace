package web

import (
	"context"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/repofiles"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/settings"
)

// requireKinds saves the kinds as required for the server (every repository).
func requireKinds(app *Server, kinds ...string) {
	m := map[string]string{}
	for _, k := range kinds {
		m[k] = "required"
	}
	app.Config.RepoFiles = m
	app.Settings.Base.RepoFiles = m
}

func missing(kinds ...string) []repofiles.Result {
	var out []repofiles.Result
	for _, k := range kinds {
		out = append(out, repofiles.Result{Kind: k, Status: repofiles.Missing})
	}
	return out
}

// A required missing kind gets the task with no click, once; recommended
// kinds wait for "Add them"; a required license with no answer is left out.
func TestRequiredFilesGetTheTaskWithoutAClick(t *testing.T) {
	t.Parallel()
	_, app, _, list := filesSite(t)
	requireKinds(app, "agents", "license")
	ctx := context.Background()
	res := missing("agents", "license", "contributing")

	app.autoRepoFilesTask(ctx, "acme/app", res)
	app.autoRepoFilesTask(ctx, "acme/app", res) // the next round, or another copy
	open := openFilesTasks(t, list)
	if len(open) != 1 || open[0].Ref != "repo-files" {
		t.Fatalf("tasks: %+v", open)
	}
	for _, p := range open[0].Paths {
		if p == "LICENSE" || p == "CONTRIBUTING.md" {
			t.Errorf("paths %v hold %s: it is unanswered or only recommended", open[0].Paths, p)
		}
	}
	if !strings.Contains(strings.Join(open[0].Paths, " "), "AGENTS.md") {
		t.Errorf("paths %v lack AGENTS.md", open[0].Paths)
	}

	// A task ended without merging is not made again by a round.
	if err := app.ownList().Closed(context.Background(), "acme/app", "repo-files"); err != nil {
		t.Fatal(err)
	}
	app.autoRepoFilesTask(ctx, "acme/app", res)
	if open := openFilesTasks(t, list); len(open) != 0 {
		t.Fatalf("redone without Make again: %+v", open)
	}
}

// On Watch only nothing is made; the next round after the mode changes makes
// it.
func TestRequiredFilesWaitOnWatchOnly(t *testing.T) {
	t.Parallel()
	_, app, _, list := filesSite(t)
	requireKinds(app, "agents")
	setModeForTest(t, app, "acme/app", settings.ModeWatch)
	app.autoRepoFilesTask(context.Background(), "acme/app", missing("agents"))
	if open := openFilesTasks(t, list); len(open) != 0 {
		t.Fatalf("made on Watch only: %+v", open)
	}
	setModeForTest(t, app, "acme/app", settings.ModeHandOut)
	app.autoRepoFilesTask(context.Background(), "acme/app", missing("agents"))
	if open := openFilesTasks(t, list); len(open) != 1 {
		t.Fatalf("tasks after the mode changed: %+v", open)
	}
}

// Nothing required: no task, and no question on Today.
func TestRecommendedFilesAreNeverAutomatic(t *testing.T) {
	t.Parallel()
	_, app, _, list := filesSite(t)
	app.autoRepoFilesTask(context.Background(), "acme/app", missing("agents", "license"))
	if open := openFilesTasks(t, list); len(open) != 0 {
		t.Fatalf("made for recommended kinds: %+v", open)
	}
	if asks := app.requiredAsks(context.Background(), "acme/app"); len(asks) != 0 {
		t.Fatalf("asks %+v for kinds nobody requires", asks)
	}
}

// A required license, security or codeowners with no answer is a Needs-you
// item with the pick's question; recommended kinds are not.
func TestRequiredLicenseAndSecurityAreAsked(t *testing.T) {
	t.Parallel()
	_, app, _, _ := filesSite(t)
	requireKinds(app, "license", "security", "codeowners")
	asks := app.requiredAsks(context.Background(), "acme/app")
	if len(asks) != 3 || asks[0].Ask != "Which license?" || asks[1].Ask != "How should people report security problems?" || asks[2].Ask != "Who should own the code?" {
		t.Fatalf("asks %+v", asks)
	}
}

// The built-in task keeps the standard tier and goes after other new work.
func TestRepoFilesTaskIsStandardAndLast(t *testing.T) {
	t.Parallel()
	_, app, _, _ := filesSite(t)
	requireKinds(app, "agents")
	app.autoRepoFilesTask(context.Background(), "acme/app", missing("agents"))
	tasks, err := app.ownList().Tasks(context.Background(), "acme/app")
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks %v, %v", tasks, err)
	}
	if !route.IsRepoFilesRef(tasks[0].Ref) || tasks[0].Tier != route.TierStandard {
		t.Fatalf("task %+v", tasks[0])
	}
}
