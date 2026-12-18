// Package identity holds the identity providers Mergepace can sign people
// in with (docs/design/access, "Identity providers"): each is an adapter on
// the integrations base (an integration.Spec with Area identity) that
// registers here, as the launcher kinds register in internal/launcher.
// Nothing outside an adapter names a provider; a new provider is a new
// adapter, not a change here.
package identity

import "github.com/mergepace/mergepace/internal/integration"

// Kind is one identity provider adapter: the Spec its settings, pages and
// API come from.
type Kind interface {
	Name() string
	Spec() integration.Spec
}

// Registry holds the identity provider kinds by name: the integrations
// base's registry for Area identity. The zero value is ready to use, and
// it is safe for concurrent use.
type Registry struct {
	integration.Registry[Kind]
}

// kinds is the registry the adapters are added to at start-up.
var kinds = new(Registry)

// Register adds k to the package's registry. It panics when k is nil, its
// name is empty, badly formed or already taken (see integration.Registry):
// programming mistakes caught at start-up.
func Register(k Kind) { kinds.Register(k) }

// KindFor returns the kind registered under name.
func KindFor(name string) (Kind, bool) { return kinds.Lookup(name) }

// Kinds returns the registered names, sorted.
func Kinds() []string { return kinds.Names() }
