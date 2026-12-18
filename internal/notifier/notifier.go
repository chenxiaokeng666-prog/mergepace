// Package notifier is the area of integrations that tell a person
// something (an email, a chat message). Each adapter is a subpackage
// (email) and registers in Registry; nothing outside an adapter names a
// service.
package notifier

import (
	"context"

	"github.com/mergepace/mergepace/internal/integration"
)

// Message is one plain-text message. Build it only from Mergepace's own
// words, numbers and references: never from outside text such as titles.
type Message struct {
	Subject string
	Body    string
}

// Notifier sends a message to one person.
type Notifier interface {
	Name() string
	Spec() integration.Spec
	// On reports whether it is set up on this server. When it isn't,
	// Send fails and Setup says what to set.
	On() bool
	// Setup is one plain line: what to set, or what is wrong with it.
	// "" when it is on.
	Setup() string
	// Send sends m to the address to, once.
	Send(ctx context.Context, to string, m Message) error
}

// Registry holds the notifiers by name.
var Registry integration.Registry[Notifier]
