package web

import (
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/listcache"
	"github.com/mergepace/mergepace/internal/store"
)

// With the clash marks full, a clash noted a moment ago is still known:
// the oldest mark goes, not everything (#3508).
func TestClashMarksEvictOldest(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	s := &Server{Now: func() time.Time { return now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s.hub.clashes = listcache.NewLRU[string, time.Time](3, 3, nil)
	for i := 0; i < 3; i++ {
		s.hub.clashes.Put(fmt.Sprint("old", i), now.Add(-time.Second))
	}
	s.waitsOnOtherCopy(httptest.NewRecorder(), agenttoken.Claims{Nonce: "new"}, now)
	if _, ok := s.hub.clashes.Get("old1"); !ok {
		t.Fatal("a clash noted a moment ago was forgotten")
	}
	if _, ok := s.hub.clashes.Get("old0"); ok {
		t.Fatal("the oldest clash mark was kept")
	}
	if _, ok := s.hub.clashes.Get("new"); !ok {
		t.Fatal("the new clash mark was not kept")
	}
	// A second clash after CopySeenWithin still counts as a copied key.
	w := httptest.NewRecorder()
	s.waitsOnOtherCopy(w, agenttoken.Claims{Nonce: "new"}, now.Add(store.CopySeenWithin))
	if w.Code != 409 {
		t.Fatalf("second clash: %d, want 409", w.Code)
	}
}
