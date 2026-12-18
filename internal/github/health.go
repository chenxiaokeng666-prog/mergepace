package github

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/safehttp"
)

// healthName is the name GitHub's calls are recorded under in Health: the
// shared client's name.
const healthName = "github"

// healthLocked is the Health GitHub's calls are recorded in: Health when
// set, else one made on first use. c.st.mu must be held.
func (c *Client) healthLocked() *integration.Health {
	if c.Health != nil {
		return c.Health
	}
	if c.Call != nil && c.Call.Health != nil {
		return c.Call.Health
	}
	if c.ownHealth == nil {
		c.ownHealth = &integration.Health{}
	}
	return c.ownHealth
}

// noteHealth records one call's outcome in Health: a failure when GitHub
// answered 5xx or no answer came, else an answer. It records here, a call
// at a time, and not inside the shared client, so Health only says how
// GitHub is doing: the client doesn't refuse calls on its backoff (a
// single failing endpoint must not hold up every other read). The
// merge check and the pages read the backoff from Status and RetryIn.
// With Call set, that client records and this does nothing.
func (c *Client) noteHealth(ctx context.Context, rawURL string, began time.Time, resp *integration.Response, err error) {
	if c.Call != nil {
		return
	}
	reason := ""
	switch {
	case err == nil && resp != nil && resp.Status >= 500:
		reason = "answered " + strconv.Itoa(resp.Status)
	case err == nil:
	case ctx.Err() != nil:
		return // the caller gave up: that says nothing about GitHub
	default:
		var ie *integration.Error
		if !errors.As(err, &ie) || ie.RateLimited || errors.Is(err, safehttp.ErrRedirect) || errors.Is(err, safehttp.ErrBlocked) {
			return
		}
		reason = "couldn't connect"
		if ie.Timeout {
			reason = "no answer in time"
		}
	}
	c.st.mu.Lock()
	h := c.healthLocked()
	c.st.mu.Unlock()
	h.Record(healthName, integration.Target(rawURL), began, c.now().Sub(began), reason)
}

// Status says whether GitHub is answering, from what every call recorded:
// working, slow, or unavailable since when and why. It is the one place the
// router, the merge check and the Setup checker read it from. When several
// hosts were called, it is the worst of them: unavailable (since the
// earliest, tried again at the latest) before slow before working.
func (c *Client) Status() integration.Status {
	c.st.mu.Lock()
	h := c.healthLocked()
	c.st.mu.Unlock()
	out := integration.Status{State: integration.Working}
	for _, st := range h.Snapshot(healthName) {
		switch st.State {
		case integration.Unavailable:
			if out.State != integration.Unavailable {
				out = st
				continue
			}
			if st.Since.Before(out.Since) {
				out.Since, out.Reason = st.Since, st.Reason
			}
			if st.RetryAt.After(out.RetryAt) {
				out.RetryAt = st.RetryAt
			}
			out.Failures = max(out.Failures, st.Failures)
		case integration.Slow:
			if out.State == integration.Working {
				out = st
			}
		}
	}
	return out
}

// RetryIn is how long until GitHub may be called again after it failed
// repeatedly (the shared backoff): 0 when it may be called now.
func (c *Client) RetryIn() time.Duration {
	st := c.Status()
	if st.State != integration.Unavailable {
		return 0
	}
	return max(0, st.RetryAt.Sub(c.now()))
}
