package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Changing only Fewest agents at once saves (#5429): it used to count as
// "Nothing changed" because the page's version left Fewest out.
func TestUsageFewestAloneSaves(t *testing.T) {
	t.Parallel()
	u := newUsageSite(t, "admin")
	st := u.app.Settings.For("acme/app")
	st.MinAgents, st.MaxAgents = 3, 10
	if err := u.app.Settings.Set(st); err != nil {
		t.Fatal(err)
	}
	v0 := u.version()

	// Lower Fewest: tighter, saves at once.
	code, loc, body := u.post(url.Values{"fewest": {"2"}, "v": {v0}, "back": {"agents"}})
	if code != http.StatusSeeOther {
		t.Fatalf("lower: %d\n%s", code, body)
	}
	if f, m, _, _ := u.numbers(); f != 2 || m != 10 {
		t.Fatalf("fewest %d most %d, want 2 and 10", f, m)
	}
	_, page := get(t, u.c, u.srv.URL+onTeam(loc))
	if !strings.Contains(page, "Fewest agents at once 3 → 2") || !strings.Contains(page, ">Undo</button>") {
		t.Fatalf("saved line:\n%s", page)
	}
	v1 := u.version()
	if v1 == v0 {
		t.Fatal("the form's version didn't change when Fewest did")
	}
	// A form still showing the old version is stale, not silently saved.
	if code, _, body := u.post(url.Values{"fewest": {"1"}, "v": {v0}, "back": {"agents"}}); code == http.StatusSeeOther || strings.Contains(body, "Nothing changed") {
		t.Fatalf("old version: %d\n%s", code, body)
	}

	// Raise Fewest (under Most): saves, asking first if it counts as looser.
	raise := url.Values{"fewest": {"4"}, "v": {v1}, "back": {"agents"}}
	code, _, body = u.post(raise)
	if code == http.StatusOK {
		if strings.Contains(body, "Nothing changed") || !strings.Contains(body, "Looser:") {
			t.Fatalf("raise:\n%s", body)
		}
		raise.Set("confirm", "1")
		code, _, _ = u.post(raise)
	}
	if code != http.StatusSeeOther {
		t.Fatalf("raise: %d", code)
	}
	if f, m, _, _ := u.numbers(); f != 4 || m != 10 {
		t.Fatalf("fewest %d most %d, want 4 and 10", f, m)
	}
}
