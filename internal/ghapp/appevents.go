package ghapp

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"
)

// AppEvents is what GitHub sends the app (#4791): the events it is
// subscribed to, in GitHub's names (e.g. "merge_group"), and the page of
// the app's settings where its owner changes them ("" when GitHub gave
// nothing safe to link to). Every installation of the app gets the same
// events, so one answer holds for the whole server.
type AppEvents struct {
	Events   []string
	Settings string
}

// Has says whether the app is subscribed to event.
func (e AppEvents) Has(event string) bool {
	return event != "" && slices.Contains(e.Events, event)
}

// Limits on what is kept of GitHub's answer: GitHub has a few dozen event
// names, each a short word.
const (
	maxAppEvents   = 200
	maxAppEventLen = 100
)

// ReadEvents reads the app's subscribed events and the link to its
// settings from GET /app, as the app. A refused or failed read is an
// error, never an empty list taken as the answer.
func (a *App) ReadEvents(ctx context.Context) (AppEvents, error) {
	var out struct {
		Slug   string   `json:"slug"`
		Events []string `json:"events"`
		Owner  *struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"owner"`
	}
	if _, err := a.call(ctx, http.MethodGet, "/app", &out); err != nil {
		return AppEvents{}, err
	}
	var e AppEvents
	for _, ev := range out.Events {
		if len(e.Events) >= maxAppEvents {
			break
		}
		if eventName(ev) && !slices.Contains(e.Events, ev) {
			e.Events = append(e.Events, ev)
		}
	}
	slices.Sort(e.Events)
	if out.Owner != nil {
		e.Settings = a.settingsLink(out.Owner.Login, out.Owner.Type, out.Slug)
	}
	return e, nil
}

// eventName says whether s can be one of GitHub's event names: a short
// word of lower-case letters, digits and underscores.
func eventName(s string) bool {
	if s == "" || len(s) > maxAppEventLen {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// urlName says whether s is safe in a link as an account's login or an
// app's slug.
func urlName(s string) bool {
	if s == "" || len(s) > 100 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// settingsLink is the page where the app's owner changes its permissions
// and events: under the organization's settings for an app an
// organization owns, under the owner's own settings otherwise. "" when a
// part is missing or not safe in a link.
func (a *App) settingsLink(owner, kind, slug string) string {
	web := a.WebBase()
	if web == "" || !urlName(slug) {
		return ""
	}
	path := "/settings/apps/" + url.PathEscape(slug) + "/permissions"
	if kind == "Organization" {
		if !urlName(owner) {
			return ""
		}
		path = "/organizations/" + url.PathEscape(owner) + path
	}
	return safeLink(web + path)
}

// EventsStore keeps the app's events in the database, one row per app,
// so a restart or another server copy reads them back instead of asking
// GitHub.
type EventsStore interface {
	AppEvents(ctx context.Context, appID int64) (AppEvents, bool, error)
	SaveAppEvents(ctx context.Context, appID int64, e AppEvents) error
	DropAppEvents(ctx context.Context, appID int64) error
}

// eventsRetry is how long Ensure waits after a failed read before it
// reads again.
const eventsRetry = 10 * time.Minute

// dropTime bounds dropping the saved answer after a failed read.
const dropTime = 5 * time.Second

// OwnEvents answers which events GitHub sends the app, read once for the
// whole server and saved (#4791). Known answers from what is saved only,
// so a page view never asks GitHub; Ensure reads only when nothing is
// saved yet, and Refresh reads again, when GitHub says the install
// changed. A refused or failed read leaves nothing saved, so the answer
// isn't known (fail closed). There is no timer. Safe for concurrent use.
type OwnEvents struct {
	App *App
	// Saved, optional, keeps the answer in the database; without it the
	// answer is kept in this copy's memory only.
	Saved EventsStore

	mu       sync.Mutex
	mem      *AppEvents
	failedAt time.Time
	reading  bool // a read is under way
	again    bool // Refresh was asked during that read: read once more
}

func (o *OwnEvents) now() time.Time {
	if o.App != nil && o.App.Now != nil {
		return o.App.Now()
	}
	return time.Now()
}

// Known is the saved answer: from the database when there is one (another
// copy may have read a newer one), else from this copy's memory. found is
// false when nothing is saved.
func (o *OwnEvents) Known(ctx context.Context) (AppEvents, bool) {
	if o.Saved != nil && o.App != nil {
		e, found, err := o.Saved.AppEvents(ctx, o.App.ID)
		if err == nil {
			o.mu.Lock()
			if found {
				o.mem = &e
			} else {
				o.mem = nil
			}
			o.mu.Unlock()
			return e, found
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.mem == nil {
		return AppEvents{}, false
	}
	return *o.mem, true
}

// Ensure reads the app's events when nothing is saved yet (in this copy's
// memory or the database), and not again within ten minutes of a failed
// read. Once an answer is saved it reads nothing: only Refresh reads then.
func (o *OwnEvents) Ensure(ctx context.Context) error {
	if o.App == nil {
		return nil
	}
	o.mu.Lock()
	skip := o.mem != nil || o.reading || (!o.failedAt.IsZero() && o.now().Sub(o.failedAt) < eventsRetry)
	o.mu.Unlock()
	if skip {
		return nil
	}
	if o.Saved != nil {
		e, found, err := o.Saved.AppEvents(ctx, o.App.ID)
		if err != nil {
			return err // not known whether one is saved: read nothing
		}
		if found {
			o.mu.Lock()
			o.mem = &e
			o.mu.Unlock()
			return nil
		}
	}
	o.mu.Lock()
	if o.mem != nil || o.reading {
		o.mu.Unlock()
		return nil
	}
	o.reading = true
	o.mu.Unlock()
	return o.readLoop(ctx)
}

// Refresh reads the app's events again now and saves them. Asked again
// while a read is under way, it reads once more after it, so a burst of
// changes makes at most two reads.
func (o *OwnEvents) Refresh(ctx context.Context) error {
	if o.App == nil {
		return nil
	}
	o.mu.Lock()
	if o.reading {
		o.again = true
		o.mu.Unlock()
		return nil
	}
	o.reading = true
	o.mu.Unlock()
	return o.readLoop(ctx)
}

// readLoop reads and saves until no Refresh came in during the read. The
// caller has set reading.
func (o *OwnEvents) readLoop(ctx context.Context) error {
	for {
		err := o.readOnce(ctx)
		o.mu.Lock()
		if !o.again || ctx.Err() != nil {
			o.reading, o.again = false, false
			o.mu.Unlock()
			return err
		}
		o.again = false
		o.mu.Unlock()
	}
}

// readOnce reads GitHub's answer and saves it; when the read fails, the
// answer saved before is dropped (it may be out of date now), so it reads
// as not known.
func (o *OwnEvents) readOnce(ctx context.Context) error {
	e, err := o.App.ReadEvents(ctx)
	if err != nil {
		o.mu.Lock()
		o.mem, o.failedAt = nil, o.now()
		o.mu.Unlock()
		if o.Saved != nil {
			// On a context of its own: a read that failed because ctx ran
			// out must still drop the old answer (#4945), else it stays
			// saved instead of reading as not known.
			dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dropTime)
			derr := o.Saved.DropAppEvents(dctx, o.App.ID)
			cancel()
			if derr != nil {
				return derr
			}
		}
		return err
	}
	o.mu.Lock()
	o.mem, o.failedAt = &e, time.Time{}
	o.mu.Unlock()
	if o.Saved != nil {
		return o.Saved.SaveAppEvents(ctx, o.App.ID, e)
	}
	return nil
}
