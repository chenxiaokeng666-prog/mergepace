package web

import (
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/settings"
)

// A full cache of one organization's reads gives up that organization's
// oldest read: another organization's read is kept and still serves its
// QuestionLabel, so it needs no new read. Nothing starts again from empty.
func TestSetupReadsEvictPerOrganization(t *testing.T) {
	t.Parallel()

	m := &setupReadMemo{}
	st := &settings.Store{}
	now := time.Now()
	cfg := config.Default()
	cfg.Tasks.QuestionLabel = "asks"
	m.keep(st, "calm/app", cfg, true, now)
	for i := range setupReadMax + 10 {
		m.keep(st, fmt.Sprintf("busy/r%d", i), cfg, true, now)
	}
	if n := m.m.Len(); n != setupReadMax {
		t.Fatalf("%d reads held, want %d", n, setupReadMax)
	}
	if _, _, had := m.take(st, "calm/app", now); !had {
		t.Fatal("another organization's read was dropped")
	}
	if _, _, had := m.take(st, "busy/r0", now); had {
		t.Fatal("the busy organization's oldest read was kept")
	}
	if _, _, had := m.take(st, fmt.Sprintf("busy/r%d", setupReadMax+9), now); !had {
		t.Fatal("the busy organization's newest read was lost")
	}
}
