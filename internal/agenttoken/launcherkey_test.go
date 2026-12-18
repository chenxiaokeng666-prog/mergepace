package agenttoken

import (
	"errors"
	"testing"
	"time"
)

// #2375: a reviewer's approval key is a start key with no worker key behind
// it: always the reviewer role, its launcher as parent, the person who
// added the launcher as maker, and it ends with its start.
func TestLauncherStartKey(t *testing.T) {
	t.Parallel()
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	r := Repo{Name: "acme/app", Host: "github.com", ID: "4242"}
	end := now.Add(2 * time.Hour)
	tok, c, err := s.MakeLauncherStart(r, "l-r1", "s-00000000a1", 3, "octo", 7, end, now)
	if err != nil {
		t.Fatal(err)
	}
	if c.Kind != KindStart || c.Parent != "launcher:l-r1" || !c.FromLauncher() || c.FromCI() || c.Role != RoleReviewer ||
		c.Start != "s-00000000a1" || c.RunAs != 3 || c.By != "octo" || c.ID != 7 || c.Expires != end.Unix() || c.SelfKey() != "launcher:l-r1" {
		t.Fatalf("claims: %+v", c)
	}
	reg := &Registry{}
	if _, err := reg.Check(s, tok, now); !errors.Is(err, ErrNotListed) {
		t.Fatalf("not listed: %v, want ErrNotListed", err)
	}
	if err := reg.Add(c, now); err != nil {
		t.Fatal(err)
	}
	// No worker key is needed behind it.
	if got, err := reg.CheckFor(s, tok, "acme/app", "github.com", "4242", now); err != nil || got.Start != c.Start {
		t.Fatalf("CheckFor = %+v, %v", got, err)
	}
	if _, err := reg.Check(s, tok, end); err == nil {
		t.Fatal("works after its start's end")
	}
	if _, err := reg.Cancel(c.Nonce, "run ended", now); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Check(s, tok, now); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled: %v", err)
	}
	// Never longer than a start's lifetime.
	_, long, err := s.MakeLauncherStart(r, "l-r1", "s-00000000a2", 3, "", 0, now.Add(48*time.Hour), now)
	if err != nil || long.Expires != now.Add(StartLifetime).Unix() {
		t.Fatalf("long end: %+v, %v", long, err)
	}
	// A record naming another parent doesn't work.
	reg2 := &Registry{}
	other := c
	other.Parent = "launcher:l-other"
	if err := reg2.Add(other, now); err != nil {
		t.Fatal(err)
	}
	if _, err := reg2.Check(s, tok, now); !errors.Is(err, ErrCancelled) {
		t.Fatalf("record with another parent: %v", err)
	}
}

func TestLauncherStartKeyRefused(t *testing.T) {
	t.Parallel()
	s, _ := NewSigner(key)
	now := time.Now()
	end := now.Add(time.Hour)
	good := Repo{Name: "acme/app", Host: "github.com", ID: "4242"}
	for name, f := range map[string]func() error{
		"no repository ID": func() error {
			_, _, err := s.MakeLauncherStart(Repo{Name: "acme/app"}, "l", "s-1", 3, "", 0, end, now)
			return err
		},
		"no launcher":  func() error { _, _, err := s.MakeLauncherStart(good, "", "s-1", 3, "", 0, end, now); return err },
		"bad launcher": func() error { _, _, err := s.MakeLauncherStart(good, "l x", "s-1", 3, "", 0, end, now); return err },
		"no start":     func() error { _, _, err := s.MakeLauncherStart(good, "l", "", 3, "", 0, end, now); return err },
		"ended":        func() error { _, _, err := s.MakeLauncherStart(good, "l", "s-1", 3, "", 0, now, now); return err },
		"login, no ID": func() error { _, _, err := s.MakeLauncherStart(good, "l", "s-1", 3, "octo", 0, end, now); return err },
		"ID, no login": func() error { _, _, err := s.MakeLauncherStart(good, "l", "s-1", 3, "", 7, end, now); return err },
		"no account":   func() error { _, _, err := s.MakeLauncherStart(good, "l", "s-1", 0, "octo", 7, end, now); return err },
	} {
		if err := f(); !errors.Is(err, ErrLauncherStart) {
			t.Errorf("%s: %v, want ErrLauncherStart", name, err)
		}
	}
	if (Claims{Kind: KindStart, Parent: "abc"}).FromLauncher() || (Claims{Parent: "launcher:x"}).FromLauncher() ||
		(Claims{Kind: KindStart, Parent: "ci:x"}).FromLauncher() {
		t.Fatal("FromLauncher on a key that isn't an approval key")
	}
}
