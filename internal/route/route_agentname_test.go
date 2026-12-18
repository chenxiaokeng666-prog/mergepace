package route

import (
	"testing"

	"github.com/mergepace/mergepace/internal/lease"
)

// mine and exactly compare the agent name through lease.SameAgent: any
// case, spaces trimmed, start ID kept.
func TestMineExactlyIgnoreNameCase(t *testing.T) {
	l := lease.Lease{Agent: "Octo/Builder-A-s-1111", Holder: "h1"}
	if !mine(l, " octo/builder-a-s-1111 ", "h1") || !exactly(l, "octo/builder-a-s-1111", "h1") {
		t.Error("same name in another case should match")
	}
	if mine(l, "octo/builder-a-s-2222", "h1") || exactly(l, "octo/builder-a-s-2222", "h1") {
		t.Error("another start ID must not match")
	}
	if exactly(l, "octo/builder-a-s-1111", "h2") {
		t.Error("another holder must not match exactly")
	}
}
