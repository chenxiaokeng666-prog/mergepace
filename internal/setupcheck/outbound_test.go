package setupcheck

import (
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/integration/safehttp"
)

func TestOutboundRow(t *testing.T) {
	t.Parallel()
	if _, ok := OutboundRow(safehttp.Outbound{}); ok {
		t.Error("the default (nothing set) shows a row")
	}

	o, err := safehttp.ParseOutbound([]string{"10.0.0.0/8", "tracker.corp.example"}, "http://bot:secret@proxy.corp.example:3128")
	if err != nil {
		t.Fatal(err)
	}
	r, ok := OutboundRow(o)
	if !ok || r.Key != KeyOutbound || r.State != Optional || r.Title != "Mergepace may call private addresses" {
		t.Fatalf("row = %+v, %v", r, ok)
	}
	want := "Looser: Mergepace may call these private addresses: 10.0.0.0/8, tracker.corp.example. " +
		"Looser: those calls go through the proxy http://proxy.corp.example:3128, which sees where they go."
	if r.NoteDetail != want {
		t.Errorf("note = %q, want %q", r.NoteDetail, want)
	}
	if strings.Contains(r.NoteDetail+r.Detail+r.Title, "secret") {
		t.Error("the row shows the proxy's password")
	}

	o, _ = safehttp.ParseOutbound(nil, "https://proxy.corp.example")
	r, ok = OutboundRow(o)
	if !ok || r.Title != "Mergepace's calls go through a proxy" || !strings.HasPrefix(r.NoteDetail, "Looser: ") ||
		strings.Contains(r.NoteDetail, "private addresses") {
		t.Errorf("proxy only: row = %+v, %v", r, ok)
	}
}
