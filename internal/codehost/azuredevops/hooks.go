package azuredevops

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/integration"
)

// This file adds each repository's service hooks and re-checks them
// (docs/design/hosts, section 1: webhooks "with a secret only Mergepace
// knows", "re-checked daily and re-added if removed"). Who calls it, when,
// and where the secret is kept sealed is the caller's part.
//
// Azure DevOps has one service hook subscription per event type, so a
// repository has one web hook subscription for each event in hookEvents.
// Build completed isn't one of them: Azure DevOps can't limit it to one
// repository, so CI results are read when a pull request event arrives or
// by the backstop timer (decided on #5149).

// hookEvents are the events Mergepace reacts to, each a subscription.
var hookEvents = []string{
	"git.pullrequest.created",
	"git.pullrequest.updated",
	"git.pullrequest.merged",
	"ms.vss-code.git-pullrequest-comment-event",
	"git.push",
}

// The publisher and consumer of every subscription Mergepace adds: Azure
// DevOps's own events, sent as an HTTP request to a web hook.
const (
	hookPublisher = "tfs"
	hookConsumer  = "webHooks"
	hookAction    = "httpRequest"
)

// narrowing are the publisher inputs that send only some of an event's
// calls (one branch, one person, one kind of update). A subscription with
// any of them set misses calls Mergepace needs, so it is fixed.
var narrowing = []string{"branch", "pushedBy", "pullrequestCreatedBy", "pullrequestReviewersContains", "notificationType", "mergeResult"}

// minSecret is the shortest secret EnsureWebhook sets on a hook: 32
// bytes, as hard to guess as a 256-bit key.
const minSecret = 32

// subscriptionJSON is the part of a service hook subscription
// EnsureWebhook reads. Azure DevOps masks the HTTP headers when it shows
// a subscription back, so the secret is never read.
type subscriptionJSON struct {
	ID               string            `json:"id"`
	Status           string            `json:"status"`
	PublisherID      string            `json:"publisherId"`
	EventType        string            `json:"eventType"`
	ConsumerID       string            `json:"consumerId"`
	ConsumerActionID string            `json:"consumerActionId"`
	PublisherInputs  map[string]string `json:"publisherInputs"`
	ConsumerInputs   map[string]string `json:"consumerInputs"`
}

// ours says whether s is a web hook for event on repoID at hookURL: the
// one EnsureWebhook keeps, whatever state it is in.
func (s subscriptionJSON) ours(event, repoID, hookURL string) bool {
	return s.EventType == event && s.PublisherID == hookPublisher && s.ConsumerID == hookConsumer &&
		s.ConsumerActionID == hookAction && strings.EqualFold(s.PublisherInputs["repository"], repoID) &&
		s.ConsumerInputs["url"] == hookURL
}

// complete says whether s is enabled, in projectID, sends every call of
// its event with the full resource, and checks the address's certificate.
func (s subscriptionJSON) complete(projectID string) bool {
	if s.Status != "enabled" || !strings.EqualFold(s.PublisherInputs["projectId"], projectID) {
		return false
	}
	for _, k := range narrowing {
		if s.PublisherInputs[k] != "" {
			return false
		}
	}
	if d := s.ConsumerInputs["resourceDetailsToSend"]; d != "" && d != "all" {
		return false
	}
	return s.ConsumerInputs["acceptUntrustedCerts"] != "true"
}

var (
	errHookSecret = errors.New("Mergepace has no usable secret for this repository's service hooks, so it added none: connect the organization again")
	errHookURL    = errors.New("Mergepace's service hook address must start with https:// and name the server: check the server's public address in its settings")
	errHookNoGo   = &hookError{msg: "Mergepace's Azure DevOps connection may not add service hooks in this project: give its account View, Edit and Delete subscriptions in the project (or make it a Project Administrator), then connect the organization again", notFound: true}
	errHookGone   = &hookError{msg: "Azure DevOps doesn't have this repository or its service hook, or Mergepace's connection can't read it: check that the repository is still there and that the connection's account can read it, then connect the organization again", notFound: true}
)

// hookError is a refusal from Azure DevOps in plain words. A refusal is
// also codehost.ErrNotFound: a repository that's gone and one the
// connection can't reach look the same, as everywhere in codehost.
type hookError struct {
	msg      string
	notFound bool
}

func (e *hookError) Error() string { return e.msg }

func (e *hookError) Is(target error) bool { return e.notFound && target == codehost.ErrNotFound }

// hookFailed maps a refused call to words that say what to do. Anything
// else passes through: the client's errors hold no secret, URL or answer.
func hookFailed(err error) error {
	var e *integration.Error
	if errors.As(err, &e) {
		switch e.Status {
		case http.StatusUnauthorized, http.StatusForbidden:
			return errHookNoGo
		case http.StatusNotFound:
			return errHookGone
		}
	}
	return err
}

// EnsureWebhook is codehost.Hooker's EnsureWebhook: it makes sure repoID
// (a repository's stable ID) has one web hook subscription for each event
// Mergepace reacts to (hookEvents), at hookURL, carrying the header
// TokenHeader with secret. It reads the repository (for its project) and
// that repository's web hook subscriptions in one query; for each event,
// an enabled, complete one at hookURL is left as it is unless replace is
// true (Azure DevOps masks the header when read back, so its secret can't
// be compared): then it is written again in place with secret, so a
// replaced secret reaches every subscription. One that is disabled, on
// probation or narrowed is replaced in place with secret, and a missing
// one is added. It never makes a second subscription for one event,
// repository and address. wrote is true when it wrote any subscription.
//
// A secret shorter than 32 bytes or with bytes other than printable ASCII
// (a newline could split the header line), a hookURL that isn't https://
// with a host, or a repoID that isn't an ID sends nothing. Azure DevOps
// refusing is an error that says what to do, never a guess that it worked.
// The secret goes only in the body of the writes, to the configured
// organization; no error holds it or the connection's token.
func (a *Adapter) EnsureWebhook(ctx context.Context, repoID, hookURL string, secret []byte, replace bool) (wrote bool, err error) {
	n, err := a.ensureWebhooks(ctx, repoID, hookURL, secret, replace)
	return n > 0, err
}

// ensureWebhooks is EnsureWebhook; added counts the subscriptions it wrote.
func (a *Adapter) ensureWebhooks(ctx context.Context, repoID, hookURL string, secret []byte, replace bool) (added int, err error) {
	repoURL, err := a.repoURL(repoID)
	if err != nil {
		return 0, err
	}
	repoID = strings.ToLower(repoID)
	if !usableSecret(secret) {
		return 0, errHookSecret
	}
	if !hookAddress(hookURL) {
		return 0, errHookURL
	}
	r, err := a.repo(ctx, repoURL)
	if errors.Is(err, codehost.ErrNotFound) {
		return 0, errHookGone
	}
	if err != nil {
		return 0, err
	}
	projectID := strings.ToLower(r.Project.ID)

	var found struct {
		Results []subscriptionJSON `json:"results"`
	}
	// A query changes nothing, so it may be sent again.
	if _, err := a.call(ctx, http.MethodPost, a.base+"/_apis/hooks/subscriptionsquery", nil, map[string]any{
		"publisherId": hookPublisher, "consumerId": hookConsumer, "consumerActionId": hookAction,
		"publisherInputFilters": []any{map[string]any{"conditions": []any{
			map[string]any{"inputId": "repository", "operator": "equals", "inputValue": repoID},
		}}},
	}, &found); err != nil {
		return 0, hookFailed(err)
	}

	for _, event := range hookEvents {
		var fix *subscriptionJSON
		done := false
		for i := range found.Results {
			s := &found.Results[i]
			if !s.ours(event, repoID, hookURL) {
				continue
			}
			if s.complete(projectID) {
				// With replace, the complete one gets the new secret.
				done, fix = !replace, s
				break
			}
			if fix == nil {
				fix = s
			}
		}
		if done {
			continue
		}
		body := hookBody(event, projectID, repoID, hookURL, secret)
		if fix != nil {
			if !guid.MatchString(fix.ID) {
				// It can't be fixed, and adding one would make a second.
				return added, errAnswer
			}
			body["id"] = fix.ID
			// Replacing with the same body twice changes nothing more.
			if _, err := a.call(ctx, http.MethodPut, a.base+"/_apis/hooks/subscriptions/"+strings.ToLower(fix.ID), nil, body, nil); err != nil {
				return added, hookFailed(err)
			}
			added++
			continue
		}
		var made subscriptionJSON
		// Sent once: a lost answer is an error, and the next check finds
		// the subscription if it was made, never a second one.
		if _, err := a.send(ctx, http.MethodPost, a.base+"/_apis/hooks/subscriptions", nil, false, body, &made); err != nil {
			return added, hookFailed(err)
		}
		if made.ID == "" {
			return added, errAnswer
		}
		added++
	}
	return added, nil
}

// hookBody is a complete, enabled web hook subscription for event on the
// repository. The secret is in its HTTP headers only.
func hookBody(event, projectID, repoID, hookURL string, secret []byte) map[string]any {
	return map[string]any{
		"publisherId": hookPublisher, "eventType": event, "resourceVersion": "1.0",
		"consumerId": hookConsumer, "consumerActionId": hookAction, "status": "enabled",
		"publisherInputs": map[string]string{"projectId": projectID, "repository": repoID},
		"consumerInputs": map[string]string{
			"url":                    hookURL,
			"httpHeaders":            TokenHeader + ": " + string(secret),
			"resourceDetailsToSend":  "all",
			"messagesToSend":         "none",
			"detailedMessagesToSend": "none",
		},
	}
}

// usableSecret says whether secret is long enough and only printable
// ASCII with no spaces: it is sent back as one header line.
func usableSecret(secret []byte) bool {
	if len(secret) < minSecret {
		return false
	}
	for _, b := range secret {
		if b <= ' ' || b > '~' {
			return false
		}
	}
	return true
}

// hookAddress says whether u is an https:// address with a host and no
// user, fragment, space or control character.
func hookAddress(u string) bool {
	if strings.ContainsFunc(u, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return false
	}
	p, err := url.Parse(u)
	return err == nil && p.Scheme == "https" && p.Hostname() != "" && p.User == nil && p.Fragment == "" && p.Opaque == ""
}
