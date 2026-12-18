package github

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// checkSuite is one check suite on a commit, as GitHub lists them.
type checkSuite struct {
	ID        int64     `json:"id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	Runs      int       `json:"latest_check_runs_count"`
	App       struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
		Name string `json:"name"`
	} `json:"app"`
}

// eachSuite calls fn for each check suite on sha, a page at a time (at
// most ciPages pages), until fn returns true. all says every suite was
// read: fn never stopped it and there were no more pages than ciPages.
// It is the one read of a commit's check suites (suitesRunning and
// PendingSuites use it).
func (c *Client) eachSuite(ctx context.Context, owner, name, sha string, fn func(checkSuite) bool) (all bool, err error) {
	for page := 1; page <= ciPages; page++ {
		var batch struct {
			Suites []checkSuite `json:"check_suites"`
		}
		if err := c.get(ctx, fmt.Sprintf("%s/commits/%s/check-suites?per_page=100&page=%d", repoPath(owner, name), sha, page), &batch); err != nil {
			return false, err
		}
		for _, s := range batch.Suites {
			if fn(s) {
				return false, nil
			}
		}
		if len(batch.Suites) < 100 {
			return true, nil
		}
	}
	return false, nil
}

// PendingSuite is a check suite from an app other than GitHub Actions
// that hasn't finished.
type PendingSuite struct {
	ID      int64
	App     string // the app's slug
	AppName string // GitHub's name for the app
}

// Name is the app's name to show a person (appName).
func (p PendingSuite) Name() string { return appName(FailedCheck{App: p.App, AppName: p.AppName}) }

// PendingSuites lists the check suites on sha that haven't finished and
// aren't GitHub Actions': the ones "Run again" asks to run once more. It
// gives at most the first ciPages pages' worth.
func (c *Client) PendingSuites(ctx context.Context, owner, name, sha string) ([]PendingSuite, error) {
	var out []PendingSuite
	_, err := c.eachSuite(ctx, owner, name, sha, func(s checkSuite) bool {
		if s.Status != "completed" && s.ID != 0 && s.App.Slug != "" && s.App.Slug != actionsSlug {
			out = append(out, PendingSuite{ID: s.ID, App: s.App.Slug, AppName: s.App.Name})
		}
		return false
	})
	return out, err
}

// RerequestCheckSuite asks GitHub to run check suite suiteID again
// (POST .../check-suites/{id}/rerequest). GitHub answers 403, 404 or 422
// when Mergepace's app may not re-request that suite; the error is then
// an *Error with that Status, and nothing was changed. It writes once and
// never retries.
func (c *Client) RerequestCheckSuite(ctx context.Context, owner, name string, suiteID int64) error {
	if suiteID <= 0 {
		return &Error{Status: http.StatusNotFound, Path: "check-suites"}
	}
	return c.send(ctx, http.MethodPost, fmt.Sprintf("%s/check-suites/%d/rerequest", repoPath(owner, name), suiteID), nil, nil)
}
