package web

import (
	"strings"
	"testing"
)

// #4547: after a finished rotation, Today's Needs you shows whoever runs
// the server one item naming the setting to remove, with one button; it
// goes once there is nothing left to remove.
func TestRotationNeedOnToday(t *testing.T) {
	t.Parallel()
	url, app := recentSite(t, func(fl *fakeLevels) LevelsStore { return &recentLevels{fakeLevels: fl} })
	// Without sign-in, whoever reaches the pages runs the server.
	app.RotationLeft = func() string { return "MERGEPACE_TOKEN_KEY_OLD" }
	_, body := get(t, noFollow(), url+"/r/acme/app/live")
	for _, want := range []string{
		"Rotation finished: remove the old value",
		"Remove MERGEPACE_TOKEN_KEY_OLD from the server&#39;s settings and restart it. Nothing uses the old key any more.",
		"See how", rotationLink,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("Needs you lacks %q:\n%s", want, body)
		}
	}
	// Started without the old value: nothing left to remove.
	app.RotationLeft = func() string { return "" }
	if _, body := get(t, noFollow(), url+"/r/acme/app/live"); strings.Contains(body, "Rotation finished") {
		t.Fatal("the item shows with nothing left to remove")
	}
}

// Only whoever runs the server sees it: not someone else signed in, not
// on the hosted server for someone not listed, and never without a
// finished rotation.
func TestRotationNeedOnlyServerAdmins(t *testing.T) {
	t.Parallel()
	left := func() string { return "MERGEPACE_TOKEN_KEY_OLD" }
	site, app, c, _ := adminSite(t, `{"login":"octo","id":1,"type":"User"}`)
	if got := app.rotationNeedFor(asSignedIn(t, site, c)); got != "" {
		t.Errorf("no rotation: %q", got)
	}
	app.RotationLeft = left
	if got := app.rotationNeedFor(asSignedIn(t, site, c)); got != "MERGEPACE_TOKEN_KEY_OLD" {
		t.Errorf("the server admin: %q", got)
	}
	app.ServerAdmins = []string{"someone"}
	if got := app.rotationNeedFor(asSignedIn(t, site, c)); got != "" {
		t.Errorf("someone not listed: %q", got)
	}

	other, oapp, oc, _ := adminSite(t, `{"login":"other","id":2,"type":"User"}`)
	oapp.RotationLeft = left
	if got := oapp.rotationNeedFor(asSignedIn(t, other, oc)); got != "" {
		t.Errorf("someone who doesn't run the server: %q", got)
	}

	hosted, happ, hc, _ := adminSite(t, `{"login":"octo","id":1,"type":"User"}`)
	happ.RotationLeft, happ.Hosted = left, true
	if got := happ.rotationNeedFor(asSignedIn(t, hosted, hc)); got != "" {
		t.Errorf("hosted, no list: %q", got)
	}
}

// The item is one row with one filled button, named first by the banner,
// and says only the setting's name.
func TestRotationNeedRow(t *testing.T) {
	t.Parallel()
	d := liveData{Repo: "acme/app", Rotation: "MERGEPACE_TOKEN_KEY_OLD"}
	rows := d.NeedRows()
	if len(rows) != 1 {
		t.Fatalf("%d rows, want 1: %+v", len(rows), rows)
	}
	r := rows[0]
	if r.Title != "Rotation finished: remove the old value" || r.Action == nil || !r.Action.Primary || r.Action.Href != rotationLink || len(r.Also) != 0 {
		t.Errorf("row %+v", r)
	}
	if n := d.FirstNeed(); n == nil || n.Text != r.Title || n.Href != rotationLink {
		t.Errorf("banner %+v", n)
	}
	if rows := (liveData{Repo: "acme/app"}).NeedRows(); len(rows) != 0 {
		t.Errorf("rows without a rotation: %+v", rows)
	}
}
