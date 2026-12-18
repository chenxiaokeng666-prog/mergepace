package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestStartStepsLogSlowOnesAndReady(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	now := time.Date(2026, 11, 23, 5, 0, 0, 0, time.UTC)
	p := &persister{now: func() time.Time { return now }, log: slog.New(slog.NewTextHandler(&buf, nil))}

	end := p.steps.begin(p, "fast step")
	now = now.Add(2 * time.Second)
	end()
	end = p.steps.begin(p, "reading saved settings")
	now = now.Add(40 * time.Second)
	if got := p.steps.waiting(now); got != "reading saved settings (40 s so far)" {
		t.Fatalf("waiting = %q", got)
	}
	now = now.Add(30 * time.Second)
	end()
	if got := p.steps.waiting(now); got != "" {
		t.Fatalf("waiting after the step = %q", got)
	}
	p.steps.ready(p)
	p.steps.ready(p) // once only
	out := buf.String()
	if strings.Contains(out, "fast step") {
		t.Errorf("a step under 5 s was logged: %s", out)
	}
	if !strings.Contains(out, "slow start step") || !strings.Contains(out, "reading saved settings") || !strings.Contains(out, "1m10s") {
		t.Errorf("slow step not logged: %s", out)
	}
	if n := strings.Count(out, "database: ready after 1m12s; slowest: reading saved settings 1m10s"); n != 1 {
		t.Errorf("ready line count %d: %s", n, out)
	}
}
