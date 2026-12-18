// Package integration is the shared base for everything Mergepace talks
// to outside itself: launchers, task sources, notifiers, usage reporters,
// code hosts and CI. Each kind of integration is an adapter that describes
// itself with a Spec and registers in a Registry; the pieces every adapter
// needs live in the sub-packages, so no adapter writes its own:
//
//   - safehttp: the outgoing client for addresses people type in (public
//     addresses only, no redirects, time limits);
//   - secret: sealing the secrets an integration keeps;
//   - sign: HMAC signatures on what is sent and checks on what arrives;
//   - Client (this package): JSON calls on top of safehttp, with retries
//     that honour rate limits, a limit per host, paging and Health;
//   - integrationtest: the conformance kit every integration passes.
//
// Vendor names stay inside their adapter's own file. How to add one is in
// docs/integrations.md.
package integration

import (
	"fmt"
	"regexp"
	"sort"
	"sync"
)

// nameRe is a valid integration name: a short lower-case name such as
// webhook (the rule launcher kinds already had).
var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// ValidName reports whether name can name an integration: 1 to 40
// characters, lower-case letters, digits, "_" and "-", starting with a
// letter or digit.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// Named is anything a Registry holds: it says its own name.
type Named interface {
	Name() string
}

// Registry holds one area's integrations by name (the launcher kinds, the
// task sources …). Adapters register at start-up. The zero value is ready
// to use, and it is safe for concurrent use.
type Registry[T Named] struct {
	mu    sync.RWMutex
	items map[string]T
}

// Register adds v under v.Name(). It panics when v is a nil interface,
// its name is empty or not a valid name (ValidName), or the name is
// already taken: these are programming mistakes caught at start-up.
func (r *Registry[T]) Register(v T) {
	if any(v) == nil {
		panic("integration: Register of a nil integration")
	}
	name := v.Name()
	if name == "" {
		panic("integration: Register of an integration with an empty name")
	}
	if !ValidName(name) {
		panic(fmt.Sprintf("integration: Register of %q: a name must be a short lower-case name such as webhook", name))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.items[name]; dup {
		panic(fmt.Sprintf("integration: %q is registered twice", name))
	}
	if r.items == nil {
		r.items = make(map[string]T)
	}
	r.items[name] = v
}

// Lookup returns the integration registered under name.
func (r *Registry[T]) Lookup(name string) (T, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.items[name]
	return v, ok
}

// Names returns the registered names, sorted.
func (r *Registry[T]) Names() []string {
	r.mu.RLock()
	names := make([]string, 0, len(r.items))
	for name := range r.items {
		names = append(names, name)
	}
	r.mu.RUnlock()
	sort.Strings(names)
	return names
}

// All returns the registered integrations in name order.
func (r *Registry[T]) All() []T {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.items))
	for name := range r.items {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]T, 0, len(names))
	for _, name := range names {
		out = append(out, r.items[name])
	}
	return out
}
