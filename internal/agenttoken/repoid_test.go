package agenttoken

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

var app = Repo{Name: "acme/app", Host: "github.com", ID: "42"}

func TestTokenFollowsTheRepositoryID(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	reg := &Registry{}
	tok, c, err := s.MakeFor(app, "octo", 7, false, now)
	if err != nil {
		t.Fatal(err)
	}
	if c.Host != "github.com" || c.RepoID != "42" {
		t.Fatalf("claims: %+v", c)
	}
	if err := reg.Add(c, now); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		name, repo, host, id string
		want                 error
	}{
		{"same repository", "acme/app", "github.com", "42", nil},
		{"renamed or transferred", "other/renamed", "github.com", "42", nil},
		{"same name, new repository", "acme/app", "github.com", "43", ErrReplaced},
		{"another repository", "acme/web", "github.com", "9", ErrOtherRepo},
		{"ID unknown", "acme/app", "github.com", "", ErrRepoIDUnknown},
		{"host unknown", "acme/app", "", "42", ErrRepoIDUnknown},
	} {
		if _, err := reg.CheckFor(s, tok, x.repo, x.host, x.id, now); !errors.Is(err, x.want) {
			t.Errorf("%s: %v, want %v", x.name, err, x.want)
		}
	}
	// Without a registry, no key is taken (fail closed).
	var none *Registry
	if _, err := none.CheckFor(s, tok, "acme/app", "github.com", "42", now); !errors.Is(err, ErrNotListed) {
		t.Errorf("nil registry: %v, want ErrNotListed", err)
	}
	if _, err := reg.CheckFor(s, "mpt_nope", "acme/app", "github.com", "42", now); !errors.Is(err, ErrMalformed) {
		t.Errorf("bad token: %v, want ErrMalformed", err)
	}
	if ErrReplaced.Error() != "This repository was replaced (different ID); its old settings, launchers and access keys are not used." {
		t.Errorf("ErrReplaced's text changed: %q", ErrReplaced)
	}
}

func TestOldTokenUsesTheFilledInID(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	changes := 0
	reg := &Registry{Changed: func() { changes++ }}
	tok, c, _ := s.Make("acme/app", "octo", now) // made before IDs were kept
	if err := reg.Add(c, now); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.CheckFor(s, tok, "acme/app", "github.com", "42", now); !errors.Is(err, ErrNoRepoID) {
		t.Fatalf("before the ID is filled in: %v, want ErrNoRepoID", err)
	}
	if n := reg.FillRepoID("ACME/app", "github.com", "42"); n != 1 || changes != 2 {
		t.Fatalf("FillRepoID changed %d tokens (%d changes), want 1 (2)", n, changes)
	}
	if n := reg.FillRepoID("acme/app", "github.com", "43"); n != 0 {
		t.Fatalf("FillRepoID replaced a recorded ID")
	}
	if _, err := reg.CheckFor(s, tok, "acme/app", "github.com", "42", now); err != nil {
		t.Fatalf("after FillRepoID: %v", err)
	}
	if _, err := reg.CheckFor(s, tok, "acme/app", "github.com", "43", now); !errors.Is(err, ErrReplaced) {
		t.Fatalf("new repository at the name: %v, want ErrReplaced", err)
	}
	unsaved, _ := reg.Unsaved(now)
	if len(unsaved) != 1 || unsaved[0].RepoID != "42" || unsaved[0].Host != "github.com" {
		t.Fatalf("the filled-in ID isn't saved: %+v", unsaved)
	}

	// After a restart, the saved record brings the ID back.
	fresh := &Registry{}
	fresh.WaitForSaved()
	fresh.Restore(reg.All(now))
	if _, err := fresh.CheckFor(s, tok, "acme/renamed", "github.com", "42", now); err != nil {
		t.Fatalf("after a restart and a rename: %v", err)
	}
}

func TestWorkerAndStartKeysFollowTheID(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	reg := &Registry{}
	web := Repo{Name: "acme/web", Host: "github.com", ID: "9"}
	wtok, w, err := s.MakeWorkerFor([]Repo{app, web}, RoleBuilder, "octo", 7, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(w, now); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.CheckFor(s, wtok, "acme/web", "github.com", "9", now); err != nil {
		t.Fatalf("worker key, its repository: %v", err)
	}
	if _, err := reg.CheckFor(s, wtok, "acme/web", "github.com", "10", now); !errors.Is(err, ErrReplaced) {
		t.Fatalf("worker key, replaced repository: %v, want ErrReplaced", err)
	}
	stok, st, err := s.MakeStart(w, "acme/app", "s-1", now)
	if err != nil {
		t.Fatal(err)
	}
	if st.Host != "github.com" || st.RepoID != "42" {
		t.Fatalf("start key didn't take the worker key's ID: %+v", st)
	}
	if err := reg.Add(st, now); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.CheckFor(s, stok, "acme/moved", "github.com", "42", now); err != nil {
		t.Fatalf("start key, renamed repository: %v", err)
	}
	if _, err := reg.CheckFor(s, stok, "acme/app", "github.com", "43", now); !errors.Is(err, ErrReplaced) {
		t.Fatalf("start key, replaced repository: %v, want ErrReplaced", err)
	}

	if _, _, err := s.MakeWorkerFor([]Repo{app, {Name: "x/y", Host: "ghe.example.com", ID: "1"}}, RoleBuilder, "octo", 7, now); !errors.Is(err, ErrRepoID) {
		t.Fatalf("two hosts in one worker key: %v, want ErrRepoID", err)
	}
	if _, _, err := s.MakeFor(Repo{Name: "acme/app", ID: "1"}, "octo", 7, false, now); !errors.Is(err, ErrRepoID) {
		t.Fatalf("ID without a host: %v, want ErrRepoID", err)
	}
}

func TestOldWorkerAndStartKeysUseFilledInIDs(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	reg := &Registry{}
	wtok, w, _ := s.MakeWorker([]string{"acme/app", "acme/web"}, RoleReviewer, "octo", 7, now)
	if err := reg.Add(w, now); err != nil {
		t.Fatal(err)
	}
	stok, st, _ := s.MakeStart(w, "acme/web", "s-2", now)
	if err := reg.Add(st, now); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.CheckFor(s, stok, "acme/web", "github.com", "9", now); !errors.Is(err, ErrNoRepoID) {
		t.Fatalf("start key before the IDs are filled in: %v, want ErrNoRepoID", err)
	}
	if n := reg.FillRepoID("acme/web", "github.com", "9"); n != 2 {
		t.Fatalf("FillRepoID changed %d tokens, want 2 (the worker and the start key)", n)
	}
	if _, err := reg.CheckFor(s, wtok, "acme/web", "github.com", "9", now); err != nil {
		t.Fatalf("worker key after FillRepoID: %v", err)
	}
	if _, err := reg.CheckFor(s, wtok, "acme/app", "github.com", "42", now); !errors.Is(err, ErrNoRepoID) {
		t.Fatalf("worker key, repository not filled in: %v, want ErrNoRepoID", err)
	}
	if _, err := reg.CheckFor(s, stok, "acme/web", "github.com", "10", now); !errors.Is(err, ErrReplaced) {
		t.Fatalf("start key, replaced: %v, want ErrReplaced", err)
	}
	if _, err := reg.CheckFor(s, stok, "acme/web", "github.com", "9", now); err != nil {
		t.Fatalf("start key after FillRepoID: %v", err)
	}
}

// A token whose IDs don't line up is refused as malformed.
func TestCheckRefusesBadRepoIDs(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	for _, c := range []Claims{
		{Repo: "acme/app", RepoID: "1"},                                                                                  // no host
		{Repo: "acme/app", Host: "github.com", RepoID: "1 2"},                                                            // space
		{Repo: "acme/app", Host: "github.com", RepoIDs: []string{"1"}},                                                   // IDs on an access key
		{Kind: KindWorker, Role: RoleBuilder, Repos: []string{"a/b", "c/d"}, Host: "github.com", RepoIDs: []string{"1"}}, // not one per repository
	} {
		c.Issued, c.Expires, c.Nonce = now.Unix(), now.Add(time.Hour).Unix(), "n"
		body, _ := json.Marshal(c)
		payload := base64.RawURLEncoding.EncodeToString(body)
		tok := Prefix + payload + "." + s.sign(payload)
		if _, err := s.Check(tok, now); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v, want ErrMalformed", strings.TrimSpace(string(body)), err)
		}
	}
}

// Tokens whose name the code host didn't have are marked gone once and are
// never filled in for a repository that later takes the name.
func TestFillRepoIDGoneIsOneShot(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	reg := &Registry{}
	tok, c, _ := s.Make("acme/gone", "octo", now)
	wtok, w, _ := s.MakeWorker([]string{"acme/gone", "acme/app"}, RoleBuilder, "octo", 1, now)
	reg.Add(c, now)
	reg.Add(w, now)
	if n := reg.FillRepoID("acme/gone", "github.com", RepoIDGone); n != 2 {
		t.Fatalf("FillRepoID marked %d tokens gone, want 2", n)
	}
	if n := reg.FillRepoID("acme/gone", "github.com", "5"); n != 0 {
		t.Fatalf("FillRepoID filled in %d gone tokens", n)
	}
	for _, k := range []string{tok, wtok} {
		if _, err := reg.CheckFor(s, k, "acme/gone", "github.com", "5", now); !errors.Is(err, ErrReplaced) {
			t.Fatalf("gone token, new repository at the name: %v, want ErrReplaced", err)
		}
	}
	if n := reg.FillRepoID("acme/app", "github.com", "42"); n != 1 {
		t.Fatalf("worker key's other repository: %d changed, want 1", n)
	}
	if _, err := reg.CheckFor(s, wtok, "acme/app", "github.com", "42", now); err != nil {
		t.Fatalf("worker key's other repository: %v", err)
	}
}

// The refusals are shown to people as they are (the API answers them as
// its error text), so each is a full sentence.
func TestRepoIDErrorsAreSentences(t *testing.T) {
	for _, err := range []error{ErrReplaced, ErrNoRepoID, ErrRepoIDUnknown, ErrOtherRepo} {
		msg := err.Error()
		if msg == "" || msg[0] < 'A' || msg[0] > 'Z' || !strings.HasSuffix(msg, ".") {
			t.Errorf("%q: want a capital letter first and a full stop last", msg)
		}
	}
}
