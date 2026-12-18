package webhook

import (
	"context"
	"testing"

	"github.com/mergepace/mergepace/internal/integration/integrationtest"
	"github.com/mergepace/mergepace/internal/launcher"
)

// The webhook kind passes the integrations conformance kit, calling
// through the kit's integration.Client.
func TestConformance(t *testing.T) {
	k := &Kind{}
	integrationtest.Run(t, k.Spec(), func(t *testing.T, f *integrationtest.Fake) integrationtest.Call {
		k := &Kind{Client: f.Client}
		l := launcher.Launcher{ID: "l-1", Repo: "acme/app", Kind: Name, Role: launcher.RoleBuilder, URL: f.URL + "/hook?m=" + f.Marker}
		return func(ctx context.Context) (string, error) {
			out, err := k.Start(ctx, l, f.Secret, request())
			return out.Detail, err
		}
	})
}
