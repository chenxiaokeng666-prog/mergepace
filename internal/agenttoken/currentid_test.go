package agenttoken

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// codeHost answers Registry.CurrentID: the repositories at each name now
// (a missing name: not readable).
type codeHost struct {
	mu  sync.Mutex
	ids map[string]string
}

func (h *codeHost) set(repo, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ids == nil {
		h.ids = map[string]string{}
	}
	if id == "" {
		delete(h.ids, strings.ToLower(repo))
		return
	}
	h.ids[strings.ToLower(repo)] = id
}

func (h *codeHost) current(_ context.Context, repo string) (string, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if id, ok := h.ids[strings.ToLower(repo)]; ok {
		return "github.com", id
	}
	return "", ""
}

// With CurrentID set, Check itself refuses a token for a replaced
// repository (with the ErrReplaced text) or one whose ID can't be read.
func TestCheckRefusesReplacedAndUnknown(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	host := &codeHost{}
	host.set("acme/app", "42")
	reg := &Registry{CurrentID: host.current}
	tok, c, err := s.MakeFor(app, "octo", 7, false, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(c, now); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Check(s, tok, now); err != nil {
		t.Fatalf("its repository: %v", err)
	}

	host.set("acme/app", "") // GitHub unreachable, or the app removed
	if _, err := reg.Check(s, tok, now); !errors.Is(err, ErrRepoIDUnknown) {
		t.Fatalf("ID unknown: %v, want ErrRepoIDUnknown (not used until known)", err)
	}

	host.set("acme/app", "43") // deleted, and another repository took the name
	_, err = reg.Check(s, tok, now)
	if !errors.Is(err, ErrReplaced) || err.Error() != "This repository was replaced (different ID); its old settings, launchers and access keys are not used." {
		t.Fatalf("replaced: %v, want ErrReplaced", err)
	}

	// A token made before IDs were kept: not used until its ID is filled in.
	otok, oc, _ := s.Make("acme/app", "octo", now)
	reg.Add(oc, now)
	if _, err := reg.Check(s, otok, now); !errors.Is(err, ErrNoRepoID) {
		t.Fatalf("old token, not filled in: %v, want ErrNoRepoID", err)
	}
	reg.FillRepoID("acme/app", "github.com", "43")
	got, err := reg.Check(s, otok, now)
	if err != nil || got.RepoID != "43" {
		t.Fatalf("old token, filled in: %+v, %v; want it to carry the recorded ID", got, err)
	}

	// Without CurrentID, Check doesn't look (tests, no code host).
	bare := &Registry{}
	if err := bare.Add(c, now); err != nil {
		t.Fatal(err)
	}
	if _, err := bare.Check(s, tok, now); err != nil {
		t.Fatalf("without CurrentID: %v", err)
	}
}

// A worker key keeps only the repositories it may still serve; with none
// left it is refused.
func TestCheckWorkerKeyDropsReplacedRepos(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	host := &codeHost{}
	host.set("acme/app", "42")
	host.set("acme/web", "9")
	reg := &Registry{CurrentID: host.current}
	web := Repo{Name: "acme/web", Host: "github.com", ID: "9"}
	wtok, w, err := s.MakeWorkerFor([]Repo{app, web}, RoleBuilder, "octo", 7, now)
	if err != nil {
		t.Fatal(err)
	}
	reg.Add(w, now)
	host.set("acme/web", "10")
	got, err := reg.Check(s, wtok, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Serves("acme/web") || !got.Serves("acme/app") || len(got.RepoIDs) != 1 || got.RepoIDs[0] != "42" {
		t.Fatalf("claims: %+v; want acme/app only", got)
	}
	if _, _, err := s.MakeStart(got, "acme/web", "s-1", now); !errors.Is(err, ErrWorkerKey) {
		t.Fatalf("start key for the replaced repository: %v, want ErrWorkerKey", err)
	}
	// acme/app's ID can't be read just now: it may come back, so the key
	// is refused for now (try again), not for good as replaced.
	host.set("acme/app", "")
	if _, err := reg.Check(s, wtok, now); !errors.Is(err, ErrRepoIDUnknown) || !errors.Is(err, ErrNotRead) || errors.Is(err, ErrReplaced) {
		t.Fatalf("one replaced, one unreadable: %v, want ErrRepoIDUnknown (ErrNotRead)", err)
	}
	host.set("acme/app", "43")
	if _, err := reg.Check(s, wtok, now); !errors.Is(err, ErrReplaced) {
		t.Fatalf("no repository left: %v, want ErrReplaced", err)
	}
}

// CheckContext reads the repository IDs under the caller's context, so a
// request that ends stops the reads.
func TestCheckContextPassesTheRequestContext(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	type ctxKey struct{}
	var got any
	reg := &Registry{CurrentID: func(ctx context.Context, repo string) (string, string) {
		got = ctx.Value(ctxKey{})
		if _, ok := ctx.Deadline(); !ok {
			t.Error("no time limit on the ID read")
		}
		return "github.com", "42"
	}}
	tok, c, _ := s.MakeFor(app, "octo", 7, false, now)
	reg.Add(c, now)
	ctx := context.WithValue(context.Background(), ctxKey{}, "request")
	if _, err := reg.CheckContext(ctx, s, tok, now); err != nil {
		t.Fatal(err)
	}
	if got != "request" {
		t.Fatalf("CurrentID's context carries %v, want the request's", got)
	}
}

// Refusals that may pass on their own (the ID can't be read right now, or
// an old token's ID isn't filled in yet) also match ErrNotRead, so callers
// say "try again later" instead of refusing the token for good. A replaced
// repository stays a plain refusal.
func TestCheckTemporaryRefusalsMatchNotRead(t *testing.T) {
	s, _ := NewSigner(key)
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	host := &codeHost{}
	reg := &Registry{CurrentID: host.current}
	tok, c, _ := s.MakeFor(app, "octo", 7, false, now)
	reg.Add(c, now)
	_, err := reg.Check(s, tok, now)
	if !errors.Is(err, ErrRepoIDUnknown) || !errors.Is(err, ErrNotRead) || err.Error() != ErrRepoIDUnknown.Error() {
		t.Fatalf("ID unknown: %v, want ErrRepoIDUnknown matching ErrNotRead, with its own text", err)
	}
	host.set("acme/app", "42")
	otok, oc, _ := s.Make("acme/app", "octo", now)
	reg.Add(oc, now)
	if _, err := reg.Check(s, otok, now); !errors.Is(err, ErrNoRepoID) || !errors.Is(err, ErrNotRead) {
		t.Fatalf("not filled in: %v, want ErrNoRepoID matching ErrNotRead", err)
	}
	wtok, w, _ := s.MakeWorkerFor([]Repo{app}, RoleBuilder, "octo", 7, now)
	reg.Add(w, now)
	host.set("acme/app", "")
	if _, err := reg.Check(s, wtok, now); !errors.Is(err, ErrRepoIDUnknown) || !errors.Is(err, ErrNotRead) {
		t.Fatalf("worker key, ID unknown: %v, want ErrRepoIDUnknown matching ErrNotRead", err)
	}
	host.set("acme/app", "43")
	if _, err := reg.Check(s, tok, now); !errors.Is(err, ErrReplaced) || errors.Is(err, ErrNotRead) {
		t.Fatalf("replaced: %v, want ErrReplaced only", err)
	}
	if _, err := reg.Check(s, wtok, now); !errors.Is(err, ErrReplaced) || errors.Is(err, ErrNotRead) {
		t.Fatalf("worker key, replaced: %v, want ErrReplaced only", err)
	}
}
