package route

import (
	"reflect"
	"testing"
	"time"
)

func TestCachedOpenPulls(t *testing.T) {
	clock := now
	r := &Router{Now: func() time.Time { return clock }}
	if _, _, ok := r.CachedOpenPulls("acme/app"); ok {
		t.Fatal("nothing is cached yet, ok = true")
	}
	opened := now.Add(-time.Hour)
	r.cacheSnapshot("acme/app", &snapshot{at: now, inFlight: []InFlight{
		{Source: "claim", Paths: []string{"x.go"}}, // a claim, not a pull request
		{PR: 9, Paths: []string{"b.go"}, fork: true},
		{PR: 7, Paths: []string{"b.go", "a.go"}, author: "bot", listed: true, opened: opened},
		{PR: 5, Paths: []string{"c.go"}, author: "ann", Branch: "fix/5-c"},
	}})
	got, at, ok := r.CachedOpenPulls("Acme/App")
	if !ok || !at.Equal(now) {
		t.Fatalf("ok = %v, at = %v", ok, at)
	}
	want := []CachedPull{
		{Number: 5, Author: "ann", Files: []string{"c.go"}, Branch: "fix/5-c"},
		{Number: 7, Author: "bot", Agent: true, Opened: opened, Files: []string{"b.go", "a.go"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pulls = %+v, want %+v", got, want)
	}
	got[1].Files[0] = "changed"
	again, _, _ := r.CachedOpenPulls("acme/app")
	if again[1].Files[0] != "b.go" {
		t.Error("the result shares memory with the cache")
	}
	if repos := r.CachedRepos(); !reflect.DeepEqual(repos, []string{"acme/app"}) {
		t.Errorf("CachedRepos = %v", repos)
	}
	clock = now.Add(2 * time.Minute) // older than CacheFor (a minute)
	if _, _, ok := r.CachedOpenPulls("acme/app"); ok {
		t.Error("an old snapshot was used")
	}
	if repos := r.CachedRepos(); len(repos) != 0 {
		t.Errorf("CachedRepos after expiry = %v", repos)
	}
}

func TestCachedHasForks(t *testing.T) {
	t.Parallel()
	r := &Router{Now: func() time.Time { return now }}
	if r.CachedHasForks("acme/app") {
		t.Error("forks reported with nothing cached")
	}
	r.cacheSnapshot("acme/app", &snapshot{at: now, inFlight: []InFlight{
		{Source: "claim", Paths: []string{"x.go"}, fork: true}, // not a pull request
		{PR: 5, Paths: []string{"c.go"}},
	}})
	if r.CachedHasForks("acme/app") {
		t.Error("forks reported with none open")
	}
	r.mu.Lock()
	s := r.cachedLocked("acme/app")
	r.mu.Unlock()
	s.inFlight = append(s.inFlight, InFlight{PR: 9, fork: true})
	if !r.CachedHasForks("Acme/App") {
		t.Error("a fork pull request was not reported")
	}
}
