package web

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/agents"
	"github.com/mergepace/mergepace/internal/agenttoken"
)

// A call Mergepace refuses is not listed in Agents seen: next_task and
// claim_task refused while the repository's settings can't be read, or its
// installation is suspended, leave no name behind.
func TestRefusedCallsAreNotAgentsSeen(t *testing.T) {
	t.Parallel()

	srv, app, _ := mergeSite(t)
	h := &repoIDHost{}
	withRepoIDs(app, h)
	routeByRepoID(app)
	app.SeenAgents = &agents.Book{Store: &agents.Memory{}}
	for _, c := range []struct{ path, body string }{
		{"/api/v1/next", `{"repo":"acme/app","agent":"b1"}`},
		{"/api/v1/claim", `{"repo":"acme/app","agent":"b1","task":"#5","paths":["a.go"]}`},
	} {
		if code, _ := post(t, srv.URL+c.path, "tok", c.body); code != http.StatusServiceUnavailable {
			t.Fatalf("%s: %d, want 503", c.path, code)
		}
	}
	if _, ok, err := app.SeenAgents.Store.AgentSeen(context.Background(), "acme/app", "b1"); err != nil || ok {
		t.Fatalf("a refused call was listed: %v %v", ok, err)
	}
}

// A reader pressing Make the key is told they aren't allowed (403), not
// that the form was wrong (422).
func TestMakeTokenReaderIs403(t *testing.T) {
	t.Parallel()

	site, _, app := signinApp(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	withPermission(t, app, "read")
	c, _ := signIn(t, site, "good")
	code, body := tokenForm(t, c, site.URL+"/connect/tokens", site.URL, url.Values{"repo": {"acme/app"}})
	if code != http.StatusForbidden || !strings.Contains(body, "Access keys need write access to acme/app. Ask an admin.") {
		t.Fatalf("reader: %d", code)
	}
}

// JSON routes answer JSON errors, and htmx parts a redirect, never an HTML
// page that would be swapped into a card.
func TestJSONAndPartRoutesAnswerNoHTMLPage(t *testing.T) {
	t.Parallel()

	site, _, app := signinApp(t)
	c, _ := signIn(t, site, "good")
	// A repository the person can't open.
	for _, p := range []string{"/r/acme/other/report.json", "/r/acme/other/report/part"} {
		resp, err := c.Get(site.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound || strings.Contains(string(b), "<html") || strings.Contains(string(b), "<!DOCTYPE") {
			t.Fatalf("%s: %d %q", p, resp.StatusCode, b)
		}
		if strings.HasSuffix(p, ".json") && !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
			t.Errorf("%s: %q, want JSON", p, resp.Header.Get("Content-Type"))
		}
	}
	_ = app

	// Signed out.
	out := noFollow()
	resp, err := out.Get(site.URL + "/r/acme/app/report.json")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") || !strings.Contains(string(b), `"error"`) {
		t.Fatalf("signed-out JSON: %d %q", resp.StatusCode, b)
	}
	req, _ := http.NewRequest(http.MethodGet, site.URL+"/r/acme/app/report/part", nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Current-URL", site.URL+"/r/acme/app/report")
	resp, err = out.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if want := "/login?next=" + url.QueryEscape("/r/acme/app/report"); resp.Header.Get("HX-Redirect") != want {
		t.Fatalf("signed-out part: %d HX-Redirect %q, want %q", resp.StatusCode, resp.Header.Get("HX-Redirect"), want)
	}
}
