package web

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/notify"
)

// #5649: a looser change made by the repository's only admin isn't put to
// that admin to confirm; the same change by someone else still is.
func TestLooserByTheOnlyAdminIsNotAskedAgain(t *testing.T) {
	_, app, h, _ := signedInMergeSite(t)
	st := notify.NewMemory()
	app.Notify = st
	app.App = nil
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 15, 2, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	h.mu.Lock()
	h.octo = "admin"
	h.mu.Unlock()
	_ = st.SeeRepo(ctx, notify.Viewer{Person: 1, Login: "octo", Repo: "acme/app", Access: "admin", Seen: now})
	move := []settingMove{{name: "Agent starts a day", was: "200", now: "1,000", looser: true}}
	app.addSettingChanged("acme/app", "octo", move, false)
	if items, err := notify.List(ctx, st, 1, 100, now); err != nil || len(items) != 0 {
		t.Fatalf("the only admin was asked about their own change: %+v, %v", items, err)
	}
	app.addSettingChanged("acme/app", "dev", move, false)
	if items, err := notify.List(ctx, st, 1, 100, now); err != nil || len(items) != 1 {
		t.Fatalf("a change by someone else wasn't put to the admin: %+v, %v", items, err)
	}
}
