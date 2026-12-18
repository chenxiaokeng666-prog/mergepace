package claudecode

import (
	"context"
	"net/http"
	"testing"

	"github.com/mergepace/mergepace/internal/integration/integrationtest"
	"github.com/mergepace/mergepace/internal/launcher"
)

// The Claude Code kind passes the integrations conformance kit, calling
// through the kit's integration.Client (BaseURL points the Fire URL's
// path at the fake).
func TestConformance(t *testing.T) {
	k := &Kind{}
	integrationtest.Run(t, k.Spec(), func(t *testing.T, f *integrationtest.Fake) integrationtest.Call {
		k := &Kind{Client: f.Client, BaseURL: f.URL}
		f.Answer = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"claude_code_session_id":"session_01abc"}`))
		}
		l := launcher.Launcher{ID: "l-1", Repo: "acme/app", Kind: Name, Role: launcher.RoleBuilder,
			URL: "https://api.anthropic.com/v1/claude_code/routines/trig_01abc/fire"}
		return func(ctx context.Context) (string, error) {
			out, err := k.Start(ctx, l, f.Secret, request())
			return out.Detail + " " + out.RunID, err
		}
	})
}
