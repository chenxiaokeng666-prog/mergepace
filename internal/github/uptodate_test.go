package github

import (
	"context"
	"net/http"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

func TestRequiresUpToDate(t *testing.T) {
	t.Parallel()
	const strictRule = `[{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":true}}]`
	const looseRule = `[{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":false}},{"type":"deletion"}]`
	notProtected := `{"message":"Branch not protected"}`
	planRefusal := `{"message":"Upgrade to GitHub Pro or make this repository public to enable this feature."}`
	for _, tc := range []struct {
		name         string
		cStatus      int
		cBody        string
		rStatus      int
		rBody        string
		required, ok bool
	}{
		{"classic strict on", 200, `{"strict":true}`, 200, `[]`, true, true},
		{"classic strict off, no rules", 200, `{"strict":false}`, 200, `[]`, false, true},
		{"not protected, no rules", 404, notProtected, 200, `[]`, false, true},
		{"checks not enabled", 404, `{"message":"Required status checks not enabled"}`, 200, `[]`, false, true},
		{"ruleset strict, branch not protected", 404, notProtected, 200, strictRule, true, true},
		{"ruleset strict, classic unreadable", 403, `{"message":"Resource not accessible by integration"}`, 200, strictRule, true, true},
		{"ruleset not strict", 404, notProtected, 200, looseRule, false, true},
		{"classic unreadable, rules say no", 403, `{"message":"Resource not accessible by integration"}`, 200, `[]`, false, false},
		{"not found for another reason", 404, `{"message":"Not Found"}`, 200, `[]`, false, false},
		{"rules unreadable", 404, notProtected, 500, `{"message":"boom"}`, false, false},
		{"plan has neither (private repo on Free)", 403, planRefusal, 403, planRefusal, false, true},
		{"plan has no rulesets, classic strict", 200, `{"strict":true}`, 403, planRefusal, true, true},
		{"plan has no rulesets, classic unreadable", 403, `{"message":"Resource not accessible by integration"}`, 403, planRefusal, false, false},
		{"classic strict wins over unreadable rules", 200, `{"strict":true}`, 500, `{}`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/acme/app/branches/main/protection/required_status_checks":
					w.WriteHeader(tc.cStatus)
					w.Write([]byte(tc.cBody))
				case "/repos/acme/app/rules/branches/main":
					w.WriteHeader(tc.rStatus)
					w.Write([]byte(tc.rBody))
				default:
					t.Errorf("asked %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
			req, ok, err := c.RequiresUpToDate(context.Background(), "acme", "app", "main")
			if req != tc.required || ok != tc.ok {
				t.Errorf("got required %v known %v (err %v), want %v %v", req, ok, err, tc.required, tc.ok)
			}
			if !ok && err == nil {
				t.Error("an unknown answer should carry the error")
			}
		})
	}
}
