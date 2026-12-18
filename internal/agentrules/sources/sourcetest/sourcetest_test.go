package sourcetest_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/agentrules/sources"
	"github.com/mergepace/mergepace/internal/agentrules/sources/sourcetest"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/integrationtest"
)

// notes is a made-up doc source that passes the suite: copy it. It reads a
// plain-text note at an address of the form notes://<name> from the fake.
type notes struct {
	client *integration.Client
	base   string
}

func (*notes) Name() string { return "notes" }
func (*notes) Spec() integration.Spec {
	return integration.Spec{Name: "notes", Title: "Notes", Area: integration.AreaDocSource, Docs: "docs/doc-sources/notes.md"}
}
func (*notes) Changes() sources.Changes { return sources.ChangesEvent }
func (*notes) Check(address string) error {
	if !strings.HasPrefix(address, "notes://") || len(address) == len("notes://") {
		return errors.New("That isn't a note address. Use one like notes://handbook.")
	}
	return nil
}
func (n *notes) Read(ctx context.Context, address string) (sources.Doc, error) {
	if err := n.Check(address); err != nil {
		return sources.Doc{}, err
	}
	resp, err := n.client.Do(ctx, integration.Request{URL: n.base + "/" + strings.TrimPrefix(address, "notes://")})
	if err != nil {
		return sources.Doc{}, err
	}
	if resp.Status != 200 {
		return sources.Doc{}, errors.New("The notes service didn't give that note. Check the address.")
	}
	return sources.Doc{Title: "A note", Text: string(resp.Body)}, nil
}

func TestMadeUpSourcePasses(t *testing.T) {
	t.Parallel()
	sourcetest.Run(t, sourcetest.Fixture{
		Bad: []string{"", "notes://", "https://example.com/a"},
		New: func(t *testing.T, f *integrationtest.Fake) sourcetest.Setup {
			return sourcetest.Setup{
				Source:  &notes{client: f.Client, base: f.URL},
				Address: "notes://handbook?m=" + f.Marker,
				Render:  func(text string) (string, []byte) { return "text/plain", []byte(text) },
			}
		},
	})
}
