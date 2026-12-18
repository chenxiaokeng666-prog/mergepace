package integration

import (
	"context"
	"log/slog"
)

// Connectable is an integration a level connects to with options, a scope
// and secrets, kept in the connections store (#346): task sources,
// notifiers and those to come. Launchers keep their own table for now.
type Connectable interface {
	Named
	// Spec says what it is and what a person gives it.
	Spec() Spec
	// Test does one harmless read with c and says what it read in plain
	// words, e.g. "Read 12 tasks from team ABC." Its error says what
	// failed, in plain words, and never holds a secret or an answer's
	// body: calls go through Client, whose errors already don't.
	Test(ctx context.Context, c Connection) (string, error)
}

// Connection is what one connection of an integration holds, opened for
// one call: its options and scope as CheckOptions and CheckScope saved
// them, and its secrets in plain. It never prints or logs its secrets.
type Connection struct {
	Options map[string]string
	Scope   map[string]string
	Secrets map[string]string
}

// String never shows the secrets (or the rest: options can name things).
func (c Connection) String() string { return "integration.Connection{secrets hidden}" }

// GoString is String, so %#v hides the secrets too.
func (c Connection) GoString() string { return c.String() }

// LogValue keeps the secrets out of slog.
func (c Connection) LogValue() slog.Value { return slog.StringValue(c.String()) }

// connectables are the integrations a level can connect to.
var connectables Registry[Connectable]

// RegisterConnectable adds c to the integrations a level can connect to
// (at start-up, in cmd/mergepace/kinds.go). It panics as Registry.Register
// does, and when c's Spec doesn't pass Check or names another integration.
func RegisterConnectable(c Connectable) {
	checkConnectable(c)
	connectables.Register(c)
}

// Connectables is the registry RegisterConnectable fills.
func Connectables() *Registry[Connectable] { return &connectables }

// RegisterConnectableIn adds c to r, with RegisterConnectable's checks
// (tests use their own registry).
func RegisterConnectableIn(r *Registry[Connectable], c Connectable) {
	checkConnectable(c)
	r.Register(c)
}

func checkConnectable(c Connectable) {
	if any(c) == nil {
		panic("integration: RegisterConnectable of a nil integration")
	}
	spec := c.Spec()
	if err := spec.Check(); err != nil {
		panic(err.Error())
	}
	if spec.Name != c.Name() {
		panic("integration: " + c.Name() + "'s Spec names " + spec.Name)
	}
}
