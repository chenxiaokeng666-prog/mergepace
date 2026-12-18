package github

import (
	"context"
	"net/http"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// ReviewsRequired reads rulesets, then classic protection; anything it
// can't read counts as not required, with the error.
func TestReviewsRequired(t *testing.T) {
	t.Parallel()
	const reviewRule = `[{"type":"deletion"},{"type":"pull_request","parameters":{"required_approving_review_count":1}}]`
	const noReviewRule = `[{"type":"pull_request","parameters":{"required_approving_review_count":0}}]`
	notProtected := `{"message":"Branch not protected"}`
	cantRead := `{"message":"Resource not accessible by integration"}`
	plan := `{"message":"Upgrade to GitHub Pro or make this repository public to enable this feature."}`
	for _, tc := range []struct {
		name             string
		rStatus          int
		rBody            string
		cStatus          int
		cBody            string
		required, errors bool
		classicAsked     bool
	}{
		{"ruleset asks for a review", 200, reviewRule, 0, "", true, false, false},
		{"ruleset asks for none, classic does", 200, noReviewRule, 200, `{"required_approving_review_count":2}`, true, false, true},
		{"no rules, classic asks for one", 200, `[]`, 200, `{"required_approving_review_count":1}`, true, false, true},
		{"no rules, classic asks for none", 200, `[]`, 200, `{"required_approving_review_count":0}`, false, false, true},
		{"no rules, not protected", 200, `[]`, 404, notProtected, false, false, true},
		{"plan without rulesets, classic asks for one", 403, plan, 200, `{"required_approving_review_count":1}`, true, false, true},
		{"rules unreadable", 403, cantRead, 0, "", false, true, false},
		{"classic unreadable", 200, `[]`, 403, cantRead, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			classic := false
			srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/acme/handbook/rules/branches/main":
					w.WriteHeader(tc.rStatus)
					w.Write([]byte(tc.rBody))
				case "/repos/acme/handbook/branches/main/protection/required_pull_request_reviews":
					classic = true
					w.WriteHeader(tc.cStatus)
					w.Write([]byte(tc.cBody))
				default:
					t.Errorf("asked %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
			got, err := c.ReviewsRequired(context.Background(), "acme", "handbook", "main")
			if got != tc.required || (err != nil) != tc.errors {
				t.Errorf("got %v, %v; want %v, error %v", got, err, tc.required, tc.errors)
			}
			if classic != tc.classicAsked {
				t.Errorf("classic protection asked: %v, want %v", classic, tc.classicAsked)
			}
		})
	}
}
