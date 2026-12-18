package agenttoken

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// #654: a worker key's setup group is signed into the key, its start keys
// inherit it, the registry keeps it, and SelfKey is the group; without one,
// SelfKey is the key itself (a start key's worker key), as before groups.
func TestSetupGroup(t *testing.T) {
	s, err := NewSigner(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	repos := []Repo{{Name: "acme/app"}}
	wtok, w, err := s.MakeWorkerInGroup(repos, RoleBuilder, "octo", 7, "grp-1", now)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Check(wtok, now)
	if err != nil || got.Group != "grp-1" || got.SelfKey() != "grp-1" {
		t.Fatalf("worker key in a group: %+v %v", got, err)
	}
	_, st, err := s.MakeStart(w, "acme/app", "s-0000abcd", now)
	if err != nil || st.Group != "grp-1" || st.SelfKey() != "grp-1" {
		t.Fatalf("start key of a grouped worker key: %+v %v", st, err)
	}
	var r Registry
	if err := r.Add(w, now); err != nil {
		t.Fatal(err)
	}
	if err := r.Add(st, now); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{w.Nonce, st.Nonce} {
		if i, ok := r.Get(n); !ok || i.Group != "grp-1" || i.SelfKey() != "grp-1" {
			t.Fatalf("registry record %s: %+v", n, i)
		}
	}

	// Without a group: the key itself, a start key's worker key.
	_, lone, _ := s.MakeWorker([]string{"acme/app"}, RoleReviewer, "octo", 7, now)
	_, ls, _ := s.MakeStart(lone, "acme/app", "s-0000abce", now)
	if lone.SelfKey() != lone.Nonce || ls.SelfKey() != lone.Nonce || ls.Group != "" {
		t.Fatalf("no group: worker %q start %q (group %q), want %q", lone.SelfKey(), ls.SelfKey(), ls.Group, lone.Nonce)
	}
	_, ac, _ := s.Make("acme/app", "octo", now)
	if ac.SelfKey() != ac.Nonce {
		t.Fatalf("access key self key %q, want its nonce", ac.SelfKey())
	}
}

// Setup groups are for worker keys and their start keys: an access key that
// names one is refused (it could only come from a forged or future key).
func TestAccessKeyWithGroupIsMalformed(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	_, c, _ := s.Make("acme/app", "octo", now)
	c.Group = "grp-1"
	tok, _, err := s.seal(c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Check(tok, now); !errors.Is(err, ErrMalformed) {
		t.Fatalf("access key with a group: %v", err)
	}
	// The group travels as "g" in the signed payload.
	payload, _, _ := strings.Cut(strings.TrimPrefix(tok, Prefix), ".")
	b, _ := base64.RawURLEncoding.DecodeString(payload)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["g"] != "grp-1" {
		t.Fatalf("payload %s", b)
	}
}
