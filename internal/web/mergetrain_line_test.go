package web

import (
	"context"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/route"
)

// repo_status's train line (#6452): the running train with its pull
// requests, or why none runs, from saved facts only.
func TestTrainLine(t *testing.T) {
	t.Parallel()
	app, ops, _, _ := trainSite(t)
	ctx := context.Background()
	line := func() string { return app.trainLine(ctx, "acme/app") }

	if got := line(); !strings.HasPrefix(got, "None: no approved pull request") {
		t.Errorf("none ready: %q", got)
	}
	ready(app, 1)
	if got := line(); !strings.Contains(got, "only one pull request is ready (#1)") {
		t.Errorf("one ready: %q", got)
	}
	app.trainBusy("acme/app") // another copy builds meanwhile
	ready(app, 2)
	if got := line(); !strings.HasPrefix(got, "None yet: #1 and #2 are ready") {
		t.Errorf("two ready: %q", got)
	}
	app.trainDone("acme/app")
	ready(app, 2)
	if got := line(); !strings.HasPrefix(got, "Running: merge train #1 with #1 and #2, testing") {
		t.Errorf("running: %q", got)
	}
	// repo_status carries it.
	if v := app.statusFor(ctx, "acme/app", route.Status{Repo: "acme/app"}); v.Train != line() {
		t.Errorf("repo_status train %q, want %q", v.Train, line())
	}

	// Trains off: why, in words, and no train shown.
	ops.mu.Lock()
	ops.on = false
	ops.mu.Unlock()
	if got := line(); !strings.HasPrefix(got, "None: ") || strings.Contains(got, "Running") {
		t.Errorf("off: %q", got)
	}
	app.train().store = nil
	if got := line(); got != "None: this server keeps no database, so it can't save a train." {
		t.Errorf("nowhere to save: %q", got)
	}
}
