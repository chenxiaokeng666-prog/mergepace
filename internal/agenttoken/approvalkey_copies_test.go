package agenttoken

import (
	"context"
	"errors"
	"testing"
	"time"
)

// #6027: a reviewer's approval key made on one server copy works for its
// whole run on that copy, on another copy, and on a copy started after a
// deploy (all reading the keys from the database, in requests mode as in
// production), until its run's end; one cancelled on any copy is refused
// on every copy (fail closed).
func TestApprovalKeyAcrossCopies(t *testing.T) {
	t.Parallel()

	s, _ := NewSigner(key)
	now := time.Date(2026, 12, 6, 17, 44, 0, 0, time.UTC)
	be := newFakeBackend()
	current := func(context.Context, string) (string, string) { return "github.com", "4242" }
	copyAt := func(at time.Time) *Registry {
		t.Helper()
		r := &Registry{CurrentID: current, Requests: true}
		r.WaitForSaved()
		if err := r.UseBackend(context.Background(), be, at); err != nil {
			t.Fatal(err)
		}
		return r
	}
	made, other := copyAt(now), copyAt(now)
	end := now.Add(3 * time.Hour)
	tok, c, err := s.MakeLauncherStart(Repo{Name: "acme/app", Host: "github.com", ID: "4242"}, "l-1", "s-00000000a1", 3, "octo", 7, end, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := made.Add(c, now); err != nil {
		t.Fatal(err)
	}
	deployed := copyAt(now.Add(10 * time.Minute))
	for _, after := range []time.Duration{time.Minute, 11 * time.Minute, 2 * time.Hour} {
		for name, r := range map[string]*Registry{"its copy": made, "another copy": other, "a copy started after a deploy": deployed} {
			if _, err := r.CheckContext(context.Background(), s, tok, now.Add(after)); err != nil {
				t.Errorf("%s, %s into the run: %v", name, after, err)
			}
		}
	}
	if _, err := deployed.CheckContext(context.Background(), s, tok, end); !errors.Is(err, ErrExpired) {
		t.Errorf("at its run's end: %v, want ErrExpired", err)
	}

	if _, err := other.Cancel(c.Nonce, "run ended", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]*Registry{"its copy": made, "the copy that cancelled it": other, "a copy started after a deploy": deployed} {
		if _, err := r.CheckContext(context.Background(), s, tok, now.Add(time.Hour)); !errors.Is(err, ErrCancelled) {
			t.Errorf("cancelled, on %s: %v", name, err)
		}
	}
}
