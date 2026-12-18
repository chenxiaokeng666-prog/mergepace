package web

import (
	"testing"

	"github.com/mergepace/mergepace/internal/events"
)

func TestEventTextRerunAfterMain(t *testing.T) {
	t.Parallel()

	got := eventText(events.Event{Kind: events.PRRerunAfterMain, PR: 5985, Detail: "0123456789ab"})
	if want := "Ran #5985's tests again: they failed while main was broken"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
