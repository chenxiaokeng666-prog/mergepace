package web

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/agentrules"
	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/settings"
)

// rulesChangingBackend is an approvals backend that changes repo's rules for
// agents right after it records an approval, as another admin's save at that
// moment would (#2608). It keeps what it recorded.
type rulesChangingBackend struct {
	app  *Server
	t    *testing.T
	mu   sync.Mutex
	kept []approvals.Approval
}

func (b *rulesChangingBackend) Add(_ context.Context, a approvals.Approval) (approvals.Approval, bool, error) {
	b.mu.Lock()
	b.kept = append(b.kept, a)
	n := len(b.kept)
	b.mu.Unlock()
	if _, _, err := b.app.Settings.Update(a.Repo, func(st *settings.Settings) {
		st.AgentRules = []agentrules.Block{{Title: fmt.Sprintf("Rule %d", n), Text: "Added after the approval was recorded."}}
	}); err != nil {
		b.t.Error(err)
	}
	return approvals.Approval{}, false, nil
}

func (b *rulesChangingBackend) For(context.Context, string, int, string) ([]approvals.Approval, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]approvals.Approval(nil), b.kept...), nil
}

// #2608: the connector's approve_pr answers the rules version it recorded on
// the approval, even when the rules change in between, with and without a
// reviewer run's approval key.
func TestConnectorApproveAnswersRecordedRulesVersion(t *testing.T) {
	t.Parallel()

	for _, withKey := range []bool{false, true} {
		t.Run(fmt.Sprintf("key %v", withKey), func(t *testing.T) {
			t.Parallel()
			_, app, _ := mergeSite(t)
			// The connector checks access through the GitHub App.
			app.App = ghapp.New(99, testAppKey(t), app.GitHub.BaseURL)
			app.App.HTTP = app.GitHub.HTTP
			app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
			octo := connectorCtx("octo", 1)
			body := `{"repo":"acme/app","agent":"rev","pr":42,"head":"abc123"}`
			if withKey {
				// The account claimed (a builder of the same routine), so
				// only the key's approval is taken.
				withReviewerKey(t, app, "octo", 1)
				key := startInfoAs(t, app, "s-00000000a1").ApprovalKey
				if key == "" {
					t.Fatal("no approval key")
				}
				body = `{"repo":"acme/app","agent":"rev-s-00000000a1","pr":42,"head":"abc123","key":"` + key + `"}`
			}
			be := &rulesChangingBackend{app: app, t: t}
			app.Approvals = &approvals.Store{}
			if err := app.Approvals.UseBackend(context.Background(), be); err != nil {
				t.Fatal(err)
			}
			var out any
			var err error
			for _, tl := range app.mcpTools(nil) {
				if tl.Name == "approve_pr" {
					out, err = tl.Call(octo, json.RawMessage(body))
				}
			}
			if err != nil {
				t.Fatalf("approve_pr: %v", err)
			}
			be.mu.Lock()
			kept := append([]approvals.Approval(nil), be.kept...)
			be.mu.Unlock()
			if len(kept) != 1 || kept[0].RulesVersion == "" {
				t.Fatalf("recorded %+v, want one approval with a rules version", kept)
			}
			ans, _ := out.(map[string]any)
			if ans["rules_version"] != kept[0].RulesVersion {
				t.Fatalf("answered rules_version %v, recorded %q", ans["rules_version"], kept[0].RulesVersion)
			}
			if now := app.rulesFor(context.Background(), "acme/app").RulesVersion; now == kept[0].RulesVersion {
				t.Fatal("the rules didn't change after the approval: the test checks nothing")
			}
		})
	}
}
