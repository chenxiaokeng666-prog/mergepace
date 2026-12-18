package web

import (
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/route"
	"strings"
	"testing"
	"time"
)

// can_merge never says yes while paused, nor while a pause can't be read.
func TestPauseMergeAnswer(t *testing.T) {
	t.Parallel()

	app, _, _ := launcherServer(t)
	yes := func() mergeAnswer {
		return mergeAnswer{Repo: "acme/app", PR: 3, Head: "abc", Decision: mergerule.Decision{Allowed: true, Why: "ok"}, MergeWith: "merge abc"}
	}
	a := yes()
	app.pauseMerge(&a)
	if !a.Allowed || app.mergesPaused("acme/app") {
		t.Fatal("not paused, but held")
	}
	if _, err := app.setPause("acme/app", "octo", time.Time{}, mayPause); err != nil {
		t.Fatal(err)
	}
	a = yes()
	app.pauseMerge(&a)
	if a.Allowed || a.MergeWith != "" || !strings.Contains(a.Why, "paused in acme/app by octo") || !app.mergesPaused("acme/app") {
		t.Fatalf("paused: %+v", a)
	}
	if _, err := app.resume("acme/app", "admin"); err != nil {
		t.Fatal(err)
	}
	app.SettingsReady = func() bool { return false }
	a = yes()
	app.pauseMerge(&a)
	if a.Allowed || !app.mergesPaused("acme/app") {
		t.Fatal("a pause that can't be read let a merge through")
	}
	if res, ok := app.pausedResult("acme/app"); !ok || res.Status != route.Wait {
		t.Fatalf("hand-out while settings load: %+v", res)
	}
}

// can_merge on the API and the connector, for a reviewer start asking
// about a head that waits for a reviewer agent: while paused it says no
// and hands out no review; once resumed the head is handed to it.
func TestPauseCanMergeHandsOutNoReview(t *testing.T) {
	t.Parallel()

	srv, app, _, connector := reviewerSite(t)
	key := reviewerKey(t, app)
	viaAPI := func() map[string]any {
		_, out := post(t, srv.URL+"/api/v1/can-merge", key, `{"repo":"acme/app","pr":42,"agent":"reviewer-s-00000000a1"}`)
		return out
	}
	viaConnector := func() map[string]any { return connector("reviewer-s-00000000a1") }
	if _, err := app.setPause("acme/app", "octo", time.Time{}, mayPause); err != nil {
		t.Fatal(err)
	}
	for name, ask := range map[string]func() map[string]any{"api": viaAPI, "connector": viaConnector} {
		out := ask()
		if out["allowed"] != false || out["review"] != nil || !strings.Contains(out["why"].(string), "paused") {
			t.Fatalf("%s while paused: %v", name, out)
		}
	}
	if _, err := app.resume("acme/app", "admin"); err != nil {
		t.Fatal(err)
	}
	for name, ask := range map[string]func() map[string]any{"api": viaAPI, "connector": viaConnector} {
		out := ask()
		if rev, _ := out["review"].(map[string]any); rev == nil || rev["status"] != "yours" {
			t.Fatalf("%s after resuming: %v", name, out)
		}
	}
}

// While paused and changes are asked on the head, can_merge names the
// pause and its next action first, then the fix: agents are told to wait
// while paused, so no fix comes before the resume.
func TestPauseComesBeforeChangesAsked(t *testing.T) {
	t.Parallel()

	srv, app, h, connector := reviewerSite(t)
	h.mu.Lock()
	h.reviews, h.comments = `[]`, `[{"body":"Review on abc123: Request changes","user":{"login":"lead"},"created_at":"2026-11-01T11:00:00Z","updated_at":"2026-11-01T11:00:00Z"}]`
	h.mu.Unlock()
	if _, err := app.setPause("acme/app", "octo", time.Time{}, mayPause); err != nil {
		t.Fatal(err)
	}
	viaAPI := func() map[string]any {
		_, out := post(t, srv.URL+"/api/v1/can-merge", "tok", `{"repo":"acme/app","pr":42,"agent":"reviewer-s-00000000a1"}`)
		return out
	}
	viaConnector := func() map[string]any { return connector("reviewer-s-00000000a1") }
	for name, ask := range map[string]func() map[string]any{"api": viaAPI, "connector": viaConnector} {
		app.forgetMerge("acme/app")
		out := ask()
		why, needs := str(out["why"]), str(out["needs"])
		pause, asked := strings.Index(why, "paused in acme/app by octo"), strings.Index(why, "Changes were asked on abc123")
		if out["allowed"] != false || out["review"] != nil || pause < 0 || asked < pause {
			t.Errorf("%s: why %q: want the pause first, then the changes asked", name, why)
		}
		if !strings.HasPrefix(needs, "An admin resumes it") || !strings.HasSuffix(needs, "Then: A new commit that fixes what was asked.") {
			t.Errorf("%s: needs %q: want the resume first, then the fix", name, needs)
		}
	}
}

// While paused and the merge brake also holds the head (main is red),
// can_merge names the pause and its next action first, then the brake's,
// as it does for changes asked (#1166).
func TestPauseComesBeforeTheBrake(t *testing.T) {
	t.Parallel()

	srv, app, h, connector := reviewerSite(t)
	h.mu.Lock()
	h.reviews, h.comments = `[]`, `[]`
	h.mu.Unlock()
	redMain(app)
	if _, err := app.setPause("acme/app", "octo", time.Time{}, mayPause); err != nil {
		t.Fatal(err)
	}
	key := reviewerKey(t, app)
	viaAPI := func() map[string]any {
		_, out := post(t, srv.URL+"/api/v1/can-merge", key, `{"repo":"acme/app","pr":42,"agent":"reviewer-s-00000000a1"}`)
		return out
	}
	viaConnector := func() map[string]any { return connector("reviewer-s-00000000a1") }
	for name, ask := range map[string]func() map[string]any{"api": viaAPI, "connector": viaConnector} {
		app.forgetMerge("acme/app")
		out := ask()
		why, needs := str(out["why"]), str(out["needs"])
		pause, red := strings.Index(why, "paused in acme/app by octo"), strings.Index(why, "Tests are failing on main")
		if out["allowed"] != false || out["review"] != nil || pause < 0 || red < pause {
			t.Errorf("%s: why %q: want the pause first, then the brake", name, why)
		}
		if !strings.HasPrefix(needs, "An admin resumes it") || !strings.Contains(needs, "Then: Tests pass on main again.") {
			t.Errorf("%s: needs %q: want the resume first, then main green", name, needs)
		}
	}
}
