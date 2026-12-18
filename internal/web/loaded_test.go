package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

func loadedPageGet(t *testing.T, srvURL string, c *http.Client) (int, string) {
	t.Helper()
	return get(t, c, srvURL+"/r/acme/app/rules/loaded")
}

func TestLoadedPageWithAndWithoutFile(t *testing.T) {
	t.Parallel()
	srv, app, _ := mergeSite(t)
	c := noFollow()
	c.Transport = srv.Client().Transport

	code, body := loadedPageGet(t, srv.URL, c)
	if code != http.StatusOK || !strings.Contains(body, "No settings file: the built-in defaults are used") ||
		!strings.Contains(body, "The built-in defaults.") || !strings.Contains(body, "merge:") {
		t.Fatalf("no file: %d\n%s", code, body)
	}

	app.SettingsFile = SettingsFile{Path: "mergepace.yml", Found: true,
		ReadAt: time.Date(2026, 11, 21, 4, 5, 0, 0, time.UTC), Hash: "0123456789abcdef0123"}
	code, body = loadedPageGet(t, srv.URL, c)
	if code != http.StatusOK || !strings.Contains(body, "mergepace.yml") || !strings.Contains(body, "2026-11-21 04:05 UTC") ||
		!strings.Contains(body, "0123456789ab") || strings.Contains(body, "0123456789abc") || !strings.Contains(body, "The server&#39;s settings file.") {
		t.Fatalf("with file: %d\n%s", code, body)
	}
}

func TestLoadedPageShowsSavedSettings(t *testing.T) {
	t.Parallel()
	srv, app, _ := mergeSite(t)
	p := mergerule.Policy{Rules: []mergerule.Rule{{Name: "only-saved-rule", Then: mergerule.Outcome{Kind: mergerule.People, People: 1}}}, Default: mergerule.Outcome{Kind: mergerule.People, People: 1}}
	st := settings.From("acme/app", app.Settings.Base)
	st.Merge = &p
	if err := app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	c := noFollow()
	c.Transport = srv.Client().Transport
	code, body := loadedPageGet(t, srv.URL, c)
	if code != http.StatusOK || !strings.Contains(body, "only-saved-rule") || !strings.Contains(body, "saved settings") {
		t.Fatalf("%d\n%s", code, body)
	}
}

func TestLoadedPageNoAccessLikeRules(t *testing.T) {
	t.Parallel()
	srv, _, _ := mergeSite(t)
	c := noFollow()
	c.Transport = srv.Client().Transport
	for _, path := range []string{"/r/acme/app/rules", "/r/acme/app/rules/loaded"} {
		code, _ := get(t, c, srv.URL+strings.Replace(path, "acme/app", "bad name/x", 1))
		if code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, code)
		}
	}
}
