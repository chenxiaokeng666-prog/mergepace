package ghapp

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// A full token cache gives up the oldest token of the installation holding
// the most, never another installation's, and never empties (#5585).
func TestTokenCacheEvictsPerInstallation(t *testing.T) {
	t.Parallel()
	a, s, now := repoTokenSetup(t)
	live := token{value: "t", expires: now.Add(time.Hour)}
	a.mu.Lock()
	tokens := a.tokenCache()
	tokens.Put(tokenKey{id: 5, repo: "other/x"}, token{value: "other", expires: now.Add(time.Hour)})
	for i := 0; tokens.Len() < maxTokens; i++ {
		tokens.Put(tokenKey{id: 1, repo: fmt.Sprintf("big/%d", i)}, live)
	}
	a.mu.Unlock()
	tok, err := a.RepoToken(context.Background(), "acme", "a")
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := a.cachedToken(tokenKey{id: 5, repo: "other/x"}); !ok || got != "other" {
		t.Fatal("another installation's token was dropped")
	}
	if _, ok := tokens.Get(tokenKey{id: 1, repo: "big/0"}); ok {
		t.Fatal("the fullest installation's oldest token was kept")
	}
	if _, ok := tokens.Get(tokenKey{id: 1, repo: "big/1"}); !ok {
		t.Fatal("more than one token was dropped")
	}
	if got, ok := a.cachedToken(tokenKey{id: 42, repo: "acme/a"}); !ok || got != tok {
		t.Fatal("the new token was not kept")
	}
	if n := tokens.Len(); n != maxTokens {
		t.Fatalf("holds %d tokens, want %d", n, maxTokens)
	}
	if got := s.minted.Load(); got != 1 {
		t.Fatalf("minted %d, want 1", got)
	}
}

// When full, expired tokens go first, before any live one.
func TestTokenCacheDropsExpiredFirst(t *testing.T) {
	t.Parallel()
	a, _, now := repoTokenSetup(t)
	a.mu.Lock()
	tokens := a.tokenCache()
	for i := 0; i < maxTokens; i++ {
		exp := now.Add(time.Hour)
		if i%2 == 0 {
			exp = now.Add(-time.Minute)
		}
		tokens.Put(tokenKey{id: 1, repo: fmt.Sprintf("x/%d", i)}, token{value: "t", expires: exp})
	}
	a.mu.Unlock()
	if _, err := a.RepoToken(context.Background(), "acme", "a"); err != nil {
		t.Fatal(err)
	}
	if n := tokens.Len(); n != maxTokens/2+1 {
		t.Fatalf("holds %d tokens, want the %d unexpired plus the new one", n, maxTokens/2)
	}
	if _, ok := tokens.Get(tokenKey{id: 1, repo: "x/1"}); !ok {
		t.Fatal("a live token was dropped while expired ones were left")
	}
}

// An expired token, or one about to expire, is never handed out: a new one
// is minted in its place.
func TestExpiredTokenIsNeverReturned(t *testing.T) {
	t.Parallel()
	a, s, now := repoTokenSetup(t)
	ctx := context.Background()
	for _, exp := range []time.Duration{-time.Minute, tokenMargin - time.Second} {
		a.mu.Lock()
		a.tokenCache().Put(tokenKey{id: 42, repo: "acme/a"}, token{value: "stale", expires: now.Add(exp)})
		a.mu.Unlock()
		tok, err := a.RepoToken(ctx, "acme", "a")
		if err != nil {
			t.Fatal(err)
		}
		if tok == "stale" {
			t.Fatalf("expiring in %v: got the stale token", exp)
		}
	}
	if got := s.minted.Load(); got != 2 {
		t.Fatalf("minted %d, want 2", got)
	}
}

// A mint that was in flight when Forget, ForgetRepo or Recheck ran isn't
// cached: the new epoch still drops everything.
func TestStaleEpochMintIsNotCached(t *testing.T) {
	t.Parallel()
	a, s, _ := repoTokenSetup(t)
	ctx := context.Background()
	key := tokenKey{id: 42, repo: "acme/a"}
	for _, forget := range []func(){
		func() { a.Forget(42) },
		func() { a.ForgetRepo("acme", "a") },
		func() { a.Recheck("acme", "a") },
	} {
		a.mu.Lock()
		epoch := a.epoch
		a.mu.Unlock()
		forget()
		if _, err := a.mintToken(ctx, key, "a", epoch); err != nil {
			t.Fatal(err)
		}
		if _, ok := a.cachedToken(key); ok {
			t.Fatal("a token minted before the epoch changed was cached")
		}
		a.remember("acme/a", install{id: 42, checked: a.Now()}, epoch)
		a.mu.Lock()
		_, ok := a.installCache().Get("acme/a")
		a.mu.Unlock()
		if ok {
			t.Fatal("a lookup made before the epoch changed was cached")
		}
	}
	// With the epoch unchanged it is cached.
	a.mu.Lock()
	epoch := a.epoch
	a.mu.Unlock()
	if _, err := a.mintToken(ctx, key, "a", epoch); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.cachedToken(key); !ok {
		t.Fatal("a current mint was not cached")
	}
	if got := s.minted.Load(); got != 4 {
		t.Fatalf("minted %d, want 4", got)
	}
}

// Full installation lookups drop only the least recently used one, never
// all of them (#5585); Forget still drops every lookup of its installation.
func TestInstallCacheEvictsOldest(t *testing.T) {
	t.Parallel()
	a, s, _ := repoTokenSetup(t)
	ctx := context.Background()
	a.mu.Lock()
	installs := a.installCache()
	for i := 0; installs.Len() < maxInstalls; i++ {
		installs.Put(fmt.Sprintf("o/%d", i), install{id: int64(1000 + i%2), checked: a.Now()})
	}
	a.mu.Unlock()
	if _, err := a.Installation(ctx, "acme", "a"); err != nil {
		t.Fatal(err)
	}
	if _, ok := installs.Get("o/0"); ok {
		t.Fatal("the least recently used lookup was kept")
	}
	if _, ok := installs.Get("o/1"); !ok {
		t.Fatal("more than one lookup was dropped")
	}
	if _, ok := installs.Get("acme/a"); !ok {
		t.Fatal("the new lookup was not kept")
	}
	if n := installs.Len(); n != maxInstalls {
		t.Fatalf("holds %d lookups, want %d", n, maxInstalls)
	}
	if _, err := a.Installation(ctx, "acme", "a"); err != nil || s.lookups.Load() != 1 {
		t.Fatalf("looked up %d times (%v), want the cached lookup reused", s.lookups.Load(), err)
	}
	a.Forget(1001)
	if _, ok := installs.Get("o/3"); ok {
		t.Fatal("Forget left a lookup of its installation")
	}
	if _, ok := installs.Get("o/2"); !ok {
		t.Fatal("Forget dropped another installation's lookup")
	}
}
