package azuredevops

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/integration"
)

// The status Mergepace posts: its name on Azure DevOps is
// "mergepace/merge-rules" (genre/name), which a branch policy ("Require a
// status to succeed") can require.
const (
	checkGenre = "mergepace"
	checkName  = "merge-rules"
)

// maxDescription is how long the status's description is kept, in
// characters: it is one line in Azure DevOps's pull request page.
const maxDescription = 200

var (
	errCheckRefused = errors.New("Azure DevOps won't take Mergepace's merge check: give the connection's token the \"Code (status)\" access (the \"Code: Read & write\" scope covers it) and Contribute in this repository, then Mergepace posts it again")
	errCheckMissing = errors.New("Azure DevOps can't find this repository or commit to post Mergepace's merge check on: check that the repository still exists and the commit was pushed, then Mergepace posts it again")
)

// statusJSON is the commit status that is created. Only these fields are
// sent.
type statusJSON struct {
	State       string        `json:"state"`
	Description string        `json:"description"`
	Context     statusContext `json:"context"`
	TargetURL   string        `json:"targetUrl,omitempty"`
}

type statusContext struct {
	Name  string `json:"name"`
	Genre string `json:"genre"`
}

var _ codehost.CheckReporter = (*Adapter)(nil)

// ReportCheck posts Mergepace's merge check on commit sha as the status
// "mergepace/merge-rules". Azure DevOps counts the newest status of one
// context, so a later report replaces the earlier: there is one per
// commit. An unknown state is posted as failed (fail closed). A refusal is
// an error that says what to do, never Azure DevOps's own text or the token.
func (a *Adapter) ReportCheck(ctx context.Context, repoID, sha string, c codehost.Check) error {
	base, err := a.repoURL(repoID)
	if err != nil {
		return err
	}
	sha = strings.ToLower(sha)
	if !commitID.MatchString(sha) {
		return codehost.ErrNotFound
	}
	c = c.Valid()
	in := statusJSON{
		State:       statusState(c.State),
		Description: describe(c),
		Context:     statusContext{Name: checkName, Genre: checkGenre},
	}
	// Only a link to a web address is sent.
	if u, err := url.Parse(c.URL); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		in.TargetURL = c.URL
	}
	// Posting the same status again changes nothing, so it may be sent
	// again.
	_, err = a.send(ctx, http.MethodPost, base+"/commits/"+sha+"/statuses", nil, true, in, nil)
	if err != nil {
		var e *integration.Error
		if errors.As(err, &e) {
			switch e.Status {
			case http.StatusUnauthorized, http.StatusForbidden:
				return errCheckRefused
			case http.StatusNotFound:
				return errCheckMissing
			}
		}
		return err
	}
	return nil
}

// statusState maps a check state to Azure DevOps's: anything but a known
// pending or pass is failed.
func statusState(s codehost.CheckState) string {
	switch s {
	case codehost.CheckPending:
		return "pending"
	case codehost.CheckPass:
		return "succeeded"
	}
	return "failed"
}

// describe is the status's one-line description: the title, then the
// summary, on one line and shortened.
func describe(c codehost.Check) string {
	d := strings.Join(strings.Fields(c.Title+" "+c.Summary), " ")
	if utf8.RuneCountInString(d) <= maxDescription {
		return d
	}
	r := []rune(d)
	return strings.TrimSpace(string(r[:maxDescription-1])) + "…"
}
