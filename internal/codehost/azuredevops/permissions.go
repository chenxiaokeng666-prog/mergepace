package azuredevops

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/mergepace/mergepace/internal/codehost"
)

// This file is what Setup and the pickers ask about optional permissions
// (codehost.Permissions). Azure DevOps has no permission a person accepts
// after connecting: connecting asks for every scope Mergepace uses
// (docs/design/hosts, "Connecting a host"), so there is nothing to ask.
// What a repository allows comes from the connection's own permissions on
// it, read fresh each time (nothing is cached, so there is nothing to
// recheck).

var _ codehost.Permissions = (*Adapter)(nil)

// errAccessOdd is an evaluation answer that isn't the one asked for.
var errAccessOdd = &connectError{msg: "Azure DevOps answered with something Mergepace can't read about this repository's permissions: try again later."}

// accessGone is a repository the connection can't see, or one that isn't
// this organization's, with what to do next.
func accessGone(repo string) error {
	return &connectError{
		msg: "Mergepace's Azure DevOps connection can't see " + repo + ": connect the organization again with an account that can write to that repository.",
		err: codehost.ErrNotFound,
	}
}

// Asks is empty: Azure DevOps has no optional permission a person accepts
// later.
func (*Adapter) Asks(context.Context) ([]codehost.Ask, error) {
	return []codehost.Ask{}, nil
}

// Access says what repo ("organization/project/repository") allows the
// connection now. Writing to it (Read and Contribute, as the connection's
// own account holds them) allows writing a pipeline file and starting
// agents in CI. Labels and the status issue are never allowed: Azure Repos
// has no issues or labels, and the adapter writes no work items. URL is
// "": there is no page to accept anything on.
//
// It fails closed: a repository the connection can't see is an error that
// says what to do, and so is any read that fails or an answer it can't
// read; nothing is allowed then.
func (a *Adapter) Access(ctx context.Context, repo string) (codehost.Access, error) {
	parts, ok := segments(repo)
	if !ok || len(parts) != 3 || !strings.EqualFold(parts[0], a.org) {
		return codehost.Access{}, accessGone(repo)
	}
	r, err := a.repo(ctx, a.base+"/"+url.PathEscape(parts[1])+"/_apis/git/repositories/"+url.PathEscape(parts[2]))
	if err != nil {
		if errors.Is(err, codehost.ErrNotFound) {
			return codehost.Access{}, accessGone(repo)
		}
		return codehost.Access{}, err
	}
	write, err := a.canWrite(ctx, "repoV2/"+strings.ToLower(r.Project.ID)+"/"+strings.ToLower(r.ID))
	if err != nil {
		if errors.Is(err, codehost.ErrNotFound) {
			return codehost.Access{}, accessGone(repo)
		}
		return codehost.Access{}, err
	}
	return codehost.Access{Allowed: map[codehost.Need]bool{
		codehost.Labels:      false,
		codehost.StatusIssue: false,
		codehost.CIAgents:    write,
		codehost.Workflows:   write,
	}}, nil
}

type evaluationJSON struct {
	Namespace   string `json:"securityNamespaceId"`
	Token       string `json:"token"`
	Permissions int64  `json:"permissions"`
	Value       bool   `json:"value"`
}

type evaluationBatchJSON struct {
	AlwaysAllowAdministrators bool             `json:"alwaysAllowAdministrators"`
	Evaluations               []evaluationJSON `json:"evaluations"`
}

// canWrite asks Azure DevOps whether the connection's own account has
// Read and Contribute on the repository with security token repoToken,
// each asked on its own in one call. Administrators count only through
// the permissions they hold (alwaysAllowAdministrators off), so a deny
// still wins. Only an answer to exactly what was asked counts.
func (a *Adapter) canWrite(ctx context.Context, repoToken string) (bool, error) {
	ask := evaluationBatchJSON{Evaluations: []evaluationJSON{
		{Namespace: gitNamespace, Token: repoToken, Permissions: permRead},
		{Namespace: gitNamespace, Token: repoToken, Permissions: permContribute},
	}}
	var got evaluationBatchJSON
	if _, err := a.call(ctx, http.MethodPost, a.base+"/_apis/security/permissionevaluationbatch", nil, ask, &got); err != nil {
		return false, fail(err)
	}
	if len(got.Evaluations) != len(ask.Evaluations) {
		return false, errAccessOdd
	}
	for i, e := range got.Evaluations {
		want := ask.Evaluations[i]
		if !strings.EqualFold(e.Namespace, want.Namespace) || !strings.EqualFold(e.Token, want.Token) || e.Permissions != want.Permissions {
			return false, errAccessOdd
		}
		if !e.Value {
			return false, nil
		}
	}
	return true, nil
}
