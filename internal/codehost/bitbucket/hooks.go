package bitbucket

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"unicode"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/codehost"
)

var _ codehost.Hooker = (*Adapter)(nil)

// hookEvents are the events Mergepace's webhook on a repository asks for:
// the ones its reads react to.
var hookEvents = []string{
	"pullrequest:created",
	"pullrequest:updated",
	"pullrequest:approved",
	"pullrequest:unapproved",
	"pullrequest:fulfilled",
	"pullrequest:rejected",
	"pullrequest:comment_created",
	"repo:push",
	"repo:commit_status_updated",
}

const (
	// hookDescription is the webhook's name in Bitbucket.
	hookDescription = "Mergepace"
	// minSecret is the shortest webhook secret EnsureWebhook takes, in bytes.
	minSecret = 16
	// maxSecret and maxHookURL keep what is sent small.
	maxSecret  = 256
	maxHookURL = 2048
)

// The errors EnsureWebhook gives. None holds the secret or the token.
var (
	// ErrHookDenied is Bitbucket refusing to show or change a repository's
	// webhooks.
	ErrHookDenied = errors.New("Bitbucket wouldn't let Mergepace add its webhook to this repository. Give the access token the webhooks permission (Webhooks: Read and write) and admin access to the repository, check that it can reach the repository, then try again.")
	// ErrHookSecret is a secret too short, too long or not plain text.
	ErrHookSecret = errors.New("Mergepace's webhook secret for Bitbucket can't be used. Make a new one in the host's settings, then try again.")
	// ErrHookURL is an address that isn't a full https:// address.
	ErrHookURL = errors.New("Mergepace's webhook address for Bitbucket isn't a full https:// address. Set the server's public address to one, then try again.")
	// errTooManyHooks is a repository with more webhooks than Mergepace
	// reads, none of them at Mergepace's address: one further down may be
	// Mergepace's, so none is added.
	errTooManyHooks = errors.New("This Bitbucket repository has more webhooks than Mergepace reads, so Mergepace can't tell whether its own is there. Remove webhooks the repository no longer uses, then try again.")
	// errHookUnfixable is a webhook listed at Mergepace's address that
	// needs fixing but has no ID Mergepace can update it by: adding another
	// would make every event arrive twice, so nothing is sent.
	errHookUnfixable = errors.New("Bitbucket lists a webhook for Mergepace that can't be updated: remove it in the repository's Webhooks settings, then try again.")
)

type hookJSON struct {
	UUID      string   `json:"uuid"`
	URL       string   `json:"url"`
	Active    bool     `json:"active"`
	Events    []string `json:"events"`
	SecretSet bool     `json:"secret_set"`
}

// hookBody is what an add or a fix sends: the only place the secret goes.
type hookBody struct {
	Description string   `json:"description"`
	URL         string   `json:"url"`
	Active      bool     `json:"active"`
	Events      []string `json:"events"`
	Secret      string   `json:"secret"`
}

// complete is a webhook that needs nothing: active, with every event
// Mergepace needs and a secret set.
func (h hookJSON) complete() bool {
	if !h.Active || !h.SecretSet {
		return false
	}
	for _, e := range hookEvents {
		if !slices.Contains(h.Events, e) {
			return false
		}
	}
	return true
}

// validSecret is a secret of plain, printable text of a sensible length:
// one Bitbucket stores as sent, so the signature it makes is checked with
// the same bytes (CheckEvent).
func validSecret(s []byte) bool {
	if len(s) < minSecret || len(s) > maxSecret || !utf8.Valid(s) {
		return false
	}
	for _, r := range string(s) {
		if !unicode.IsPrint(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// validHookURL is a full https:// address with a host and nothing in it
// that could be a secret (a user or password).
func validHookURL(s string) bool {
	if len(s) > maxHookURL {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.Hostname() != "" && u.User == nil && u.Fragment == "" && u.Opaque == ""
}

// EnsureWebhook makes sure repository repoID (one read before, by Repo)
// has exactly one webhook at hookURL that is active, asks for every event
// in hookEvents and is signed with secret (codehost.Hooker;
// docs/design/hosts, section 1: added on connect, re-checked and re-added
// if removed).
//
// It lists the repository's webhooks. A complete one at hookURL is left
// alone (no write) unless replace is true: then it is written again in
// place with secret, since Bitbucket only says a secret is set
// (secret_set), never which. One at hookURL that is inactive, misses an
// event or has no secret is fixed in place, with secret and the events it
// already had kept. When there is none, one is added. A second webhook at
// one address is never made, and at most one is written: when one at
// hookURL is listed but none there has a usable ID to write it by, nothing
// is sent and errHookUnfixable says to remove it; when the list is longer
// than Mergepace reads and none of what it read is at hookURL, nothing is
// added.
//
// wrote is true when Mergepace wrote to Bitbucket (added, fixed or
// replaced the webhook), false when there was nothing to do. An unknown
// repository is codehost.ErrNotFound, and a bad secret or address is
// refused, all before any call. A refusal from Bitbucket is ErrHookDenied.
// The secret is sent only in the request's body: it is never in an error,
// a log line or what is returned.
func (a *Adapter) EnsureWebhook(ctx context.Context, repoID, hookURL string, secret []byte, replace bool) (wrote bool, err error) {
	if !validSecret(secret) {
		return false, ErrHookSecret
	}
	if !validHookURL(hookURL) {
		return false, ErrHookURL
	}
	hooks, err := a.repoURL(repoID, "hooks")
	if err != nil {
		return false, err
	}
	page, err := list[hookJSON](ctx, a, withQuery(hooks, url.Values{"pagelen": {"100"}}))
	if errors.Is(err, codehost.ErrNotFound) {
		return false, ErrHookDenied
	}
	if err != nil {
		return false, err
	}
	fix, seen, done := pickHook(page.Items, hookURL, replace)
	if done {
		return false, nil
	}
	if seen && fix == nil {
		// Never a POST when one at hookURL was listed: it would be a second.
		return false, errHookUnfixable
	}
	body := hookBody{Description: hookDescription, URL: hookURL, Active: true, Events: hookEvents, Secret: string(secret)}
	r, err := a.request(ctx, hooks)
	if err != nil {
		return false, err
	}
	switch {
	case fix != nil:
		if r.URL, err = a.repoURL(repoID, "hooks", fix.UUID); err != nil {
			return false, err
		}
		body.Events = withEvents(fix.Events)
		r.Method = http.MethodPut
		r.Idempotent = true // the same body again changes nothing
	case page.More:
		return false, errTooManyHooks
	default:
		r.Method = http.MethodPost // sent at most once: a retry could add a second
	}
	if _, err := a.client.JSON(ctx, r, body, nil); err != nil {
		if errors.Is(fail(err), codehost.ErrNotFound) {
			return false, ErrHookDenied
		}
		return false, err
	}
	return true, nil
}

// pickHook chooses, among the webhooks listed, the one at hookURL to
// write. done is a complete one there with replace false: nothing to
// write. Otherwise fix is the one to write in place, nil when none at
// hookURL has a usable ID; with replace a complete one goes first, so the
// webhook that sends events gets the new secret. seen says one at hookURL
// was listed at all.
func pickHook(items []hookJSON, hookURL string, replace bool) (fix *hookJSON, seen, done bool) {
	for i, h := range items {
		if h.URL != hookURL {
			continue
		}
		seen = true
		if h.complete() && !replace {
			return nil, true, true
		}
		if !uuid.MatchString(h.UUID) {
			continue
		}
		if fix == nil || (h.complete() && !fix.complete()) {
			fix = &items[i]
		}
	}
	return fix, seen, false
}

// withEvents is have and every event Mergepace needs, each once, in the
// order first seen: a fix keeps what someone else asked the webhook for.
func withEvents(have []string) []string {
	out := make([]string, 0, len(have)+len(hookEvents))
	for _, e := range append(slices.Clone(have), hookEvents...) {
		if e != "" && !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out
}
