package bitbucket

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/integration"
)

// This file is what "Connect a workspace" lists (docs/design/hosts,
// section 1): the workspaces a signed-in person owns, and a workspace's
// repositories. Both read with the person's own sign-in token, as Identity
// does, never the connection's. Nothing is saved here.

// Workspace is a Bitbucket workspace a person can connect: an organization.
type Workspace struct {
	// ID is the workspace's UUID, as Bitbucket writes it: it survives a
	// rename.
	ID string
	// Slug is the name in addresses and paths.
	Slug string
	// Name is the display name; "" when it isn't usable.
	Name string
}

// connectError is a failure in plain words; it never holds the token or
// Bitbucket's own text.
type connectError struct {
	msg string
	err error
}

func (e *connectError) Error() string { return e.msg }
func (e *connectError) Unwrap() error { return e.err }

var (
	errConnectNoToken = &connectError{msg: "There is no Bitbucket sign-in to read your workspaces with; sign in with Bitbucket again."}
	errConnectDenied  = &connectError{msg: "Bitbucket didn't let this sign-in read the workspaces; sign in with Bitbucket again, or ask an owner of the workspace."}
	errConnectGone    = &connectError{msg: "Bitbucket says that workspace isn't there or isn't one you can read; pick another workspace or ask its owner.", err: codehost.ErrNotFound}
	errConnectOdd     = &connectError{msg: "Bitbucket answered with something Mergepace can't read; try again later."}
	errConnectTooMany = &connectError{msg: "There are more than Mergepace can list at once, too many to show them all; connect a smaller workspace or ask an owner for help."}
)

// membershipJSON is one of /2.0/user/permissions/workspaces' answers.
type membershipJSON struct {
	Permission string `json:"permission"`
	Workspace  struct {
		UUID string `json:"uuid"`
		Slug string `json:"slug"`
		Name string `json:"name"`
	} `json:"workspace"`
}

// connectList reads all pages of a list with the person's token, mapping
// failures to plain words. The token goes only to the configured host (the
// client refuses a next page on another one).
func connectList[T any](ctx context.Context, a *Adapter, accessToken, u string) (integration.Page[T], error) {
	first := integration.Request{Method: http.MethodGet, URL: u,
		Header: http.Header{"Authorization": {"Bearer " + accessToken}}}
	page, err := integration.Pages(ctx, a.client, first, func(r *integration.Response) ([]T, string, error) {
		var body struct {
			Values []T    `json:"values"`
			Next   string `json:"next"`
		}
		if err := json.Unmarshal(r.Body, &body); err != nil {
			return nil, "", errConnectOdd
		}
		return body.Values, body.Next, nil
	})
	return page, connectFail(err)
}

func connectFail(err error) error {
	var e *integration.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &e) && !e.RateLimited && e.Status == http.StatusNotFound:
		return errConnectGone
	case errors.As(err, &e) && !e.RateLimited && (e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden):
		return errConnectDenied
	}
	return err // the client's errors hold no secret
}

// ConnectableWorkspaces lists the workspaces the person who signed in with
// accessToken owns, from /2.0/user/permissions/workspaces (Bitbucket
// filters to owners and the answer is checked again: any other level, or
// one it doesn't know, never counts as admin). Anything it can't read is an
// error, and so is a list over the cap.
func (a *Adapter) ConnectableWorkspaces(ctx context.Context, accessToken string) ([]Workspace, error) {
	if accessToken == "" {
		return nil, errConnectNoToken
	}
	u := withQuery(a.url("user", "permissions", "workspaces"),
		url.Values{"q": {`permission="owner"`}, "pagelen": {strconv.Itoa(pageLen)}})
	page, err := connectList[membershipJSON](ctx, a, accessToken, u)
	if err != nil {
		return nil, err
	}
	if page.More {
		return nil, errConnectTooMany
	}
	out := make([]Workspace, 0, len(page.Items))
	for _, m := range page.Items {
		if m.Permission != "owner" {
			continue
		}
		w := m.Workspace
		if !uuid.MatchString(w.UUID) || !slug.MatchString(w.Slug) {
			return nil, errConnectOdd
		}
		out = append(out, Workspace{ID: w.UUID, Slug: w.Slug, Name: text(w.Name)})
	}
	return out, nil
}

// WorkspaceRepos lists the repositories of workspace (its slug or UUID),
// read with the person's own accessToken. Every repository belongs to that
// workspace: an answer for another one is an error. Anything it can't read
// is an error, and so is a list over the cap.
func (a *Adapter) WorkspaceRepos(ctx context.Context, accessToken, workspace string) ([]codehost.Repo, error) {
	if accessToken == "" {
		return nil, errConnectNoToken
	}
	byID := uuid.MatchString(workspace)
	if !byID && !slug.MatchString(workspace) {
		return nil, errConnectGone
	}
	page, err := connectList[repoJSON](ctx, a, accessToken,
		withQuery(a.url("repositories", workspace), url.Values{"pagelen": {strconv.Itoa(pageLen)}}))
	if err != nil {
		return nil, err
	}
	if page.More {
		return nil, errConnectTooMany
	}
	out := make([]codehost.Repo, 0, len(page.Items))
	for _, r := range page.Items {
		wsName, _, ok := split(r.FullName)
		if !uuid.MatchString(r.UUID) || !uuid.MatchString(r.Workspace.UUID) || !ok {
			return nil, errConnectOdd
		}
		// Its path, its workspace's slug and UUID, and the other
		// repositories' all have to agree with the workspace asked for.
		if byID && !strings.EqualFold(r.Workspace.UUID, workspace) ||
			!byID && !strings.EqualFold(wsName, workspace) ||
			slug.MatchString(r.Workspace.Slug) && !strings.EqualFold(r.Workspace.Slug, wsName) ||
			len(out) > 0 && out[0].OwnerID != r.Workspace.UUID {
			return nil, errConnectOdd // it isn't the workspace's
		}
		out = append(out, r.repo(a.web, r.FullName))
	}
	return out, nil
}
