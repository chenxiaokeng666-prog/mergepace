package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/setupcheck"
)

// #3812: the Repository files step shows its heading once: the step's
// title, not again as the card's own.
func TestSetupRepoFilesHeadingOnce(t *testing.T) {
	t.Parallel()
	site, app := connectorApp(t, "admin")
	app.Setup = &fakeSetup{ok: true, checked: setupChecked, rows: []setupcheck.Row{
		row(setupcheck.KeyInstalled, setupcheck.Done, "Mergepace is installed"),
		{Key: setupcheck.KeyRepoFiles, State: setupcheck.Optional, Title: "Repository files", Detail: "AGENTS.md is missing."},
	}}
	browser, _ := signIn(t, site, "good")
	_, body := get(t, browser, site.URL+"/r/acme/app/setup")
	if n := strings.Count(body, "Repository files"); n != 1 {
		t.Fatalf("the heading shows %d times, want once\n%s", n, body)
	}
	if !strings.Contains(body, "AGENTS.md is missing.") {
		t.Fatalf("the card's detail is gone\n%s", body)
	}
}

// pressLabelOK presses "Create the label": it goes back to Setup with the
// saved notice.
func pressLabelOK(t *testing.T, c *http.Client, srv string) {
	t.Helper()
	if code, loc, body := press(t, c, srv, "label"); code != http.StatusSeeOther || loc != "/r/acme/app/setup?saved=label" {
		t.Fatalf("label: %d %q\n%s", code, loc, body)
	}
}

// #3812: Create the label says it made the label, on the page it returns to.
func TestSetupCreateLabelSaysSo(t *testing.T) {
	t.Parallel()
	f := &refreshingSetup{fakeSetup: fakeSetup{ok: true, checked: setupChecked, rows: []setupcheck.Row{labelRow(), requireRow("ready")}}}
	srv, _, _, c := setupSite(t, f)
	pressLabelOK(t, c, srv.URL)
	_, body := get(t, c, srv.URL+"/r/acme/app/setup?saved=label")
	if !strings.Contains(body, `<div class="ui-notice" role="status"><p>Created the label `) {
		t.Fatalf("no confirmation after Create the label\n%s", body)
	}
	_, plain := get(t, c, srv.URL+"/r/acme/app/setup")
	if strings.Contains(plain, "Created the label ") {
		t.Fatalf("the confirmation stays on a plain visit\n%s", plain)
	}
}
