package bitbucket

import (
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

func TestPlan(t *testing.T) {
	t.Parallel()
	a := New(Config{ID: "x"})
	if got := codehost.PlanNeeded(a); got != "Bitbucket Premium" {
		t.Fatalf("PlanNeeded = %q", got)
	}
	// No address is confirmed in Atlassian's docs, so no link is guessed,
	// and codehost.Billing hands the page nothing.
	if got := a.Billing("my ws"); len(got) != 0 {
		t.Fatalf("Billing = %+v, want no link", got)
	}
}
