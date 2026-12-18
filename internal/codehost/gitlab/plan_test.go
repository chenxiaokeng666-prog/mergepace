package gitlab

import (
	"context"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

func TestPlan(t *testing.T) {
	t.Parallel()
	tok := func(context.Context) (string, error) { return "t", nil }
	for _, base := range []string{"https://gitlab.com", "https://git.example.com"} {
		a, err := New(Config{ID: "x", BaseURL: base, Token: tok})
		if err != nil {
			t.Fatal(err)
		}
		if got := codehost.PlanNeeded(a); got != "GitLab Ultimate" {
			t.Fatalf("%s: PlanNeeded = %q", base, got)
		}
		// No billing address is confirmed in GitLab's docs, so none is guessed.
		if got := codehost.Billing(a, "grp/sub group"); len(got) != 0 {
			t.Fatalf("%s: Billing = %+v, want no link", base, got)
		}
	}
}
