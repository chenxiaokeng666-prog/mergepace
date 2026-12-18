package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/approvals"
)

// carryForgets is an approvals backend that keeps carry-over decisions
// and notes which ones it was asked to forget.
type carryForgets struct {
	mu     sync.Mutex
	forgot []string // "repo base"
	err    error
}

func (c *carryForgets) Add(context.Context, approvals.Approval) (approvals.Approval, bool, error) {
	return approvals.Approval{}, false, nil
}

func (c *carryForgets) For(context.Context, string, int, string) ([]approvals.Approval, error) {
	return nil, nil
}

func (c *carryForgets) ForgetApprovalCarries(_ context.Context, repo, base string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	c.forgot = append(c.forgot, repo+" "+base)
	return nil
}

func (c *carryForgets) list() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.forgot)
}

// #5101: a forced push to a branch (or its deletion) forgets the approval
// carry-over decisions read against it as a base branch; a plain push or a
// tag forgets nothing; when they can't be forgotten the delivery fails, so
// it can be sent again.
func TestForcedPushForgetsApprovalCarries(t *testing.T) {
	t.Parallel()
	app, srv := boardServer(t)
	be := &carryForgets{}
	app.Approvals = &approvals.Store{}
	if err := app.Approvals.UseBackend(context.Background(), be); err != nil {
		t.Fatal(err)
	}
	push := func(ref, extra string) int {
		body := `{"ref":"` + ref + `","after":"4444dddd",` + extra + `"repository":{"full_name":"acme/app","default_branch":"main"}}`
		return deliver(t, srv.URL, "push", body, sign("s3cret", body))
	}
	for _, p := range []struct{ ref, extra string }{
		{"refs/heads/release", ``},
		{"refs/tags/v1", `"forced":true,`},
		{"refs/heads/main", `"forced":true,`},
		{"refs/heads/release", `"forced":true,`},
		{"refs/heads/old", `"deleted":true,`},
	} {
		if code := push(p.ref, p.extra); code != http.StatusNoContent {
			t.Fatalf("push %s %s: %d", p.ref, p.extra, code)
		}
	}
	if got, want := be.list(), []string{"acme/app main", "acme/app release", "acme/app old"}; !slices.Equal(got, want) {
		t.Fatalf("forgot %v, want %v", got, want)
	}
	be.mu.Lock()
	be.err = errors.New("database down")
	be.mu.Unlock()
	if code := push("refs/heads/main", `"forced":true,`); code != http.StatusServiceUnavailable {
		t.Fatalf("couldn't forget: %d, want %d so it is sent again", code, http.StatusServiceUnavailable)
	}
}
