package agenttoken

import (
	"errors"
	"testing"
	"time"
)

// #564: a CI job's start key has no worker key behind it; it carries the
// start record's role and tier and works until it ends or is cancelled.
func TestCIStartKey(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	r := Repo{Name: "acme/app", Host: "github.com", ID: "4242"}
	tok, c, err := s.MakeCIStart(r, "l-ci1", "s-00000000c1", RoleReviewer, "strong", now)
	if err != nil {
		t.Fatal(err)
	}
	if c.Kind != KindStart || c.Parent != "ci:l-ci1" || !c.FromCI() || c.Role != RoleReviewer || c.Tier != "strong" ||
		c.Start != "s-00000000c1" || c.By != "" || c.ID != 0 || c.Expires != now.Add(StartLifetime).Unix() {
		t.Fatalf("claims: %+v", c)
	}
	reg := &Registry{}
	// Only while listed, so it can be cancelled.
	if _, err := reg.Check(s, tok, now); !errors.Is(err, ErrCancelled) {
		t.Fatalf("not listed: %v, want ErrCancelled", err)
	}
	if err := reg.Add(c, now); err != nil {
		t.Fatal(err)
	}
	got, err := reg.CheckFor(s, tok, "acme/app", "github.com", "4242", now)
	if err != nil || got.Start != c.Start {
		t.Fatalf("CheckFor = %+v, %v", got, err)
	}
	if _, err := reg.CheckFor(s, tok, "acme/app", "github.com", "5555", now); !errors.Is(err, ErrReplaced) {
		t.Fatalf("replaced repository: %v, want ErrReplaced", err)
	}
	// Saved and read back after a restart, it still works; cancelled, it stops.
	saved, _ := reg.Unsaved(now)
	again := &Registry{}
	again.WaitForSaved()
	again.Restore(saved)
	if _, err := again.Check(s, tok, now); err != nil {
		t.Fatalf("after a restart: %v", err)
	}
	if _, err := again.Cancel(c.Nonce, "claim given back", now); err != nil {
		t.Fatal(err)
	}
	if _, err := again.Check(s, tok, now); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled: %v", err)
	}
	if _, err := again.Check(s, tok, now.Add(StartLifetime)); err == nil {
		t.Fatal("expired key works")
	}
	// A key whose saved record names another parent doesn't work.
	reg2 := &Registry{}
	other := c
	other.Parent = "ci:l-other"
	if err := reg2.Add(other, now); err != nil {
		t.Fatal(err)
	}
	if _, err := reg2.Check(s, tok, now); !errors.Is(err, ErrCancelled) {
		t.Fatalf("record with another parent: %v", err)
	}
}

func TestCIStartKeyRefused(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Now()
	good := Repo{Name: "acme/app", Host: "github.com", ID: "4242"}
	for name, f := range map[string]func() error{
		"no repository ID": func() error {
			_, _, err := s.MakeCIStart(Repo{Name: "acme/app"}, "l", "s-1", RoleBuilder, "", now)
			return err
		},
		"no launcher":  func() error { _, _, err := s.MakeCIStart(good, "", "s-1", RoleBuilder, "", now); return err },
		"bad launcher": func() error { _, _, err := s.MakeCIStart(good, "l x", "s-1", RoleBuilder, "", now); return err },
		"no start":     func() error { _, _, err := s.MakeCIStart(good, "l", "", RoleBuilder, "", now); return err },
		"no role":      func() error { _, _, err := s.MakeCIStart(good, "l", "s-1", "", "", now); return err },
		"bad tier":     func() error { _, _, err := s.MakeCIStart(good, "l", "s-1", RoleBuilder, "huge", now); return err },
	} {
		if err := f(); !errors.Is(err, ErrCIStart) {
			t.Errorf("%s: %v, want ErrCIStart", name, err)
		}
	}
	// A worker's start key isn't a CI one.
	if (Claims{Kind: KindStart, Parent: "abc"}).FromCI() || (Claims{Parent: "ci:x"}).FromCI() {
		t.Fatal("FromCI on a key that isn't a CI start key")
	}
}
