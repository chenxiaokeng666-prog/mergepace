package startevent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"testing"

	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/integrationtest"
	"github.com/mergepace/mergepace/internal/launcher"
)

// kitHost is a code host adapter that calls through the kit's
// integration.Client, so the kind passes the conformance kit end to end:
// its details and errors keep the token, the address and the answer out.
// (The GitHub adapter stays on internal/github's client until #349 moves
// configured hosts onto the base; its own tests are in
// internal/github/dispatch_test.go.)
type kitHost struct {
	client *integration.Client
	base   string
	marker string
	token  string
}

func (h kitHost) Dispatch(ctx context.Context, repo, file string, inputs map[string]string) (launcher.Outcome, error) {
	u := fmt.Sprintf("%s/repos/%s/actions/workflows/%s/dispatches?m=%s", h.base, repo, url.PathEscape(file), h.marker)
	header := http.Header{}
	header.Set("Authorization", "Bearer "+h.token)
	resp, err := h.client.Do(ctx, integration.Request{Method: http.MethodPost, URL: u, Header: header, Body: []byte(`{}`)})
	if err != nil {
		var ie *integration.Error
		if errors.As(err, &ie) && ie.Sent {
			return launcher.Outcome{Result: launcher.ResultPending, Detail: "No answer; it may have started."}, err
		}
		return launcher.Outcome{Result: launcher.ResultFailed, Detail: err.Error()}, err
	}
	switch {
	case resp.Status >= 200 && resp.Status < 300:
		return launcher.Outcome{Result: launcher.ResultSent, RunID: "1", Detail: "started"}, nil
	case resp.Status == http.StatusTooManyRequests:
		return launcher.Outcome{Result: launcher.ResultLimited, Detail: "rate limited"}, nil
	}
	return launcher.Outcome{Result: launcher.ResultFailed, Detail: fmt.Sprintf("answered %d", resp.Status)}, nil
}

func (h kitHost) HasWorkflow(context.Context, string, string) (bool, error) { return true, nil }

// The start event kind passes the integrations conformance kit.
func TestConformance(t *testing.T) {
	k := &Kind{}
	integrationtest.Run(t, k.Spec(), func(t *testing.T, f *integrationtest.Fake) integrationtest.Call {
		k := &Kind{Host: kitHost{client: f.Client, base: f.URL, marker: f.Marker, token: f.Secret}, Enabled: on}
		return func(ctx context.Context) (string, error) {
			out, err := k.Start(ctx, startEventLauncher(), "", request())
			return out.Detail + " " + out.RunID, err
		}
	})
}
