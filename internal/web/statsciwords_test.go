package web

import (
	"testing"

	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/stats"
)

// The CI words stats reads (mergerule.Facts.CIState) must equal the code
// host client's check states, or stats would count a state under the wrong
// name.
func TestStatsCIWordsMatchCodeHostStates(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ local, host string }{
		{stats.CIPassing, github.ChecksPassing}, {stats.CIFailing, github.ChecksFailing},
		{stats.CIPending, github.ChecksPending}, {stats.CINone, github.ChecksNone},
	} {
		if c.local != c.host {
			t.Errorf("stats CI word %q differs from the code host's %q", c.local, c.host)
		}
	}
}
