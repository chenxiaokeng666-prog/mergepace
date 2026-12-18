package azuredevops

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

// This file is what "Connect an Azure DevOps organization" lists
// (docs/design/hosts, section 1): the configured organization's projects
// and a project's Git repositories, read with the signed-in person's own
// token, as Identity does, never the connection's. Which of them the
// person may connect comes from Role, not from these lists. Nothing is
// saved here.

// Project is an Azure DevOps project of the configured organization.
type Project struct {
	// ID is the project's stable ID: it survives a rename.
	ID string
	// Name is the project's name.
	Name string
}

// connectError is a failure in plain words; it never holds the token or
// Azure DevOps's own text.
type connectError struct {
	msg string
	err error
}

func (e *connectError) Error() string { return e.msg }
func (e *connectError) Unwrap() error { return e.err }

var (
	errConnectNoToken = &connectError{msg: "There is no Azure DevOps sign-in to read your projects with: sign in with Azure DevOps again."}
	errConnectDenied  = &connectError{msg: "Azure DevOps didn't let this sign-in read the projects: sign in with Azure DevOps again, or ask an administrator of the organization."}
	errConnectGone    = &connectError{msg: "Azure DevOps says that project isn't there or isn't one you can read: pick another project or ask its administrator.", err: codehost.ErrNotFound}
	errConnectOdd     = &connectError{msg: "Azure DevOps answered with something Mergepace can't read: try again later."}
	errConnectTooMany = &connectError{msg: "There are more than 500 to list, too many to show them all: connect a smaller organization or ask for fewer projects."}
)

// connectList reads a list answer ({"value": [...]}) and every page after
// it, with the person's token. next gives the continuation token from an
// answer's headers; it is added to the first address's query.
func connectList[T any](ctx context.Context, a *Adapter, accessToken, u string, q url.Values) (integration.Page[T], error) {
	q.Set("api-version", apiVersion)
	first := integration.Request{
		URL:    u + "?" + q.Encode(),
		Header: http.Header{"Authorization": {"Bearer " + accessToken}},
	}
	used := map[string]bool{} // a token sent back again would cut the list short
	page, err := integration.Pages(ctx, a.http, first, func(r *integration.Response) ([]T, string, error) {
		if r.Status != http.StatusOK { // Azure DevOps's sign-in page answers 203
			return nil, "", errConnectDenied
		}
		var list struct {
			Value []T `json:"value"`
		}
		if err := json.Unmarshal(r.Body, &list); err != nil || list.Value == nil {
			return nil, "", errConnectOdd
		}
		token := r.Header.Get(continuationHeader)
		if token == "" {
			return list.Value, "", nil
		}
		if used[token] {
			return nil, "", errConnectOdd
		}
		used[token] = true
		next := url.Values{}
		for k, v := range q {
			next[k] = v
		}
		next.Set("continuationToken", token)
		return list.Value, u + "?" + next.Encode(), nil
	})
	return page, connectFail(err)
}

func connectFail(err error) error {
	var e *integration.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &e) && e.Status == http.StatusNotFound:
		return errConnectGone
	case errors.As(err, &e) && (e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden):
		return errConnectDenied
	}
	return err // the client's errors hold no secret
}

// usableToken is a token that can go in a header.
func usableToken(t string) bool {
	return t != "" && !strings.ContainsFunc(t, func(r rune) bool { return r <= ' ' || r == 0x7f })
}

// ConnectableProjects lists the organization's projects that the person
// who signed in with accessToken can see (Azure DevOps shows each person
// only their own), through every page. Anything it can't read is an
// error, and so is a list over the cap.
func (a *Adapter) ConnectableProjects(ctx context.Context, accessToken string) ([]Project, error) {
	if accessToken == "" {
		return nil, errConnectNoToken
	}
	if !usableToken(accessToken) {
		return nil, errConnectDenied
	}
	type projectAnswer struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	page, err := connectList[projectAnswer](ctx, a, accessToken, a.base+"/_apis/projects",
		url.Values{"$top": {strconv.Itoa(pageSize)}, "stateFilter": {"wellFormed"}})
	if err != nil {
		return nil, err
	}
	if page.More {
		return nil, errConnectTooMany
	}
	out := make([]Project, 0, len(page.Items))
	for _, p := range page.Items {
		if !guid.MatchString(p.ID) || p.Name == "" {
			return nil, errConnectOdd
		}
		out = append(out, Project{ID: strings.ToLower(p.ID), Name: p.Name})
	}
	return out, nil
}

// ProjectRepos lists the Git repositories of the project with Azure
// DevOps's ID projectID, disabled ones left out, read with the person's
// own accessToken. Each is mapped as Repo maps one: the organization is
// the owner. Anything it can't read is an error, and so is a list over
// the cap.
func (a *Adapter) ProjectRepos(ctx context.Context, accessToken, projectID string) ([]codehost.Repo, error) {
	if accessToken == "" {
		return nil, errConnectNoToken
	}
	if !usableToken(accessToken) {
		return nil, errConnectDenied
	}
	if !guid.MatchString(projectID) {
		return nil, errConnectGone
	}
	orgID, err := a.organizationID(ctx)
	if err != nil {
		return nil, err
	}
	page, err := connectList[repoJSON](ctx, a, accessToken,
		a.base+"/"+strings.ToLower(projectID)+"/_apis/git/repositories", url.Values{})
	if err != nil {
		return nil, err
	}
	if page.More {
		return nil, errConnectTooMany
	}
	out := make([]codehost.Repo, 0, len(page.Items))
	for _, r := range page.Items {
		if !guid.MatchString(r.ID) || !guid.MatchString(r.Project.ID) || r.Name == "" || r.Project.Name == "" ||
			!strings.EqualFold(r.Project.ID, projectID) {
			return nil, errConnectOdd
		}
		if r.IsDisabled {
			continue
		}
		out = append(out, a.mapRepo(r, orgID, "", ""))
	}
	return out, nil
}
