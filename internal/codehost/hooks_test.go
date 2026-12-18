package codehost_test

import (
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/codehost/codehosttest"
)

// TestHookerIsAskedByTypeAssertion: the core finds a host's webhooks by a
// type assertion, and a host that has them declares CapWebhooks.
func TestHookerIsAskedByTypeAssertion(t *testing.T) {
	t.Parallel()
	var h codehost.Host = codehosttest.NewFake()
	if _, ok := h.(codehost.Hooker); !ok || !h.Caps().Has(codehost.CapWebhooks) {
		t.Errorf("the made-up host: Hooker %v, Caps %v; want both", ok, h.Caps())
	}
}
