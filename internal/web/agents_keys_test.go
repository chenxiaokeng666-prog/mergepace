package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
)

// downBackend is an access-key database whose writes fail.
type downBackend struct{ agenttoken.Backend }

func (downBackend) Changed(context.Context, time.Time, time.Time) ([]agenttoken.Issued, time.Time, error) {
	return nil, time.Now(), nil
}

func (downBackend) Insert(context.Context, agenttoken.Issued, time.Time) error {
	return errors.New("connection refused")
}

// Making a key says why it can't: the database is down (not "still
// reading", though that error matches too), or the saved keys aren't read yet.
func TestMakeKeyDatabaseMessages(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		setup      func(app *Server)
		want, lack string
	}{
		{"database down", func(app *Server) {
			if err := app.Issued.UseBackend(context.Background(), downBackend{}, time.Now()); err != nil {
				t.Fatal(err)
			}
		}, "reach its database right now", "still reading"},
		{"keys not read yet", func(app *Server) { app.Issued.WaitForSaved() }, "still reading its saved access keys", "reach its database"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app, u, _ := launcherServer(t)
			tc.setup(app)
			site := strings.TrimSuffix(u, "/api/v1/launchers")
			code, body := tokenForm(t, http.DefaultClient, site+"/connect/tokens", "", url.Values{"repo": {"acme/app"}, "name": {"k"}})
			if code != http.StatusUnprocessableEntity || !strings.Contains(body, tc.want) || strings.Contains(body, tc.lack) {
				t.Fatalf("%d, want a page saying %q and not %q:\n%s", code, tc.want, tc.lack, body)
			}
		})
	}
}
