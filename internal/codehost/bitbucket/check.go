package bitbucket

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/integration"
)

// The merge check on Bitbucket Cloud is a commit build status: the only
// kind a branch restriction ("Minimum successful builds") can require.
const (
	// CheckKey is the build status's key. People require it by this name,
	// and posting again with it replaces the earlier status, so a commit
	// has one.
	CheckKey = "mergepace"
	// checkName is the build status's title in Bitbucket.
	checkName = "Mergepace merge rules"
	// maxDescription is the most characters Bitbucket keeps of a status's
	// description.
	maxDescription = 255
)

var _ codehost.CheckReporter = (*Adapter)(nil)

type statusJSON struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	State       string `json:"state"`
	Description string `json:"description,omitempty"`
	URL         string `json:"url"`
}

// buildState maps the check's state to Bitbucket's. A state it doesn't
// know is a failure: never a pass it wasn't given.
func buildState(s codehost.CheckState) string {
	switch s {
	case codehost.CheckPending:
		return "INPROGRESS"
	case codehost.CheckPass:
		return "SUCCESSFUL"
	}
	return "FAILED"
}

// description is the title and the summary on one line, shortened to what
// Bitbucket keeps.
func description(c codehost.Check) string {
	d := strings.Join(strings.Fields(c.Title+" "+c.Summary), " ")
	if utf8.RuneCountInString(d) <= maxDescription {
		return d
	}
	r := []rune(d)
	return strings.TrimSpace(string(r[:maxDescription-1])) + "…"
}

// errCheckDenied is what a caller sees when Bitbucket refuses the status.
var errCheckDenied = errors.New("Bitbucket wouldn't take Mergepace's merge check. Give the access token write access to repositories (repository:write) and check that it can reach this repository.")

// errCheckURL is what a caller sees when the check has no link.
var errCheckURL = errors.New("Mergepace has no page address for this merge check, and Bitbucket needs one: set the server's public address, then try again.")

// ReportCheck posts the merge check on commit sha as the build status
// "mergepace", replacing the one already there. Bitbucket needs a link
// with every status, so a check without one is refused before any call.
func (a *Adapter) ReportCheck(ctx context.Context, repoID, sha string, c codehost.Check) error {
	c = c.Valid()
	if strings.TrimSpace(c.URL) == "" {
		return errCheckURL
	}
	if !commitHash.MatchString(sha) {
		return codehost.ErrNotFound
	}
	u, err := a.repoURL(repoID, "commit", sha, "statuses", "build")
	if err != nil {
		return err
	}
	r, err := a.request(ctx, u)
	if err != nil {
		return err
	}
	r.Method = http.MethodPost
	r.Idempotent = true // the same key replaces the status: sending it again is safe
	body := statusJSON{Key: CheckKey, Name: checkName, State: buildState(c.State), Description: description(c), URL: c.URL}
	_, err = a.client.JSON(ctx, r, body, nil)
	var ie *integration.Error
	if errors.As(err, &ie) && !ie.RateLimited && (ie.Status == http.StatusUnauthorized || ie.Status == http.StatusForbidden || ie.Status == http.StatusNotFound) {
		return errCheckDenied
	}
	return err
}
