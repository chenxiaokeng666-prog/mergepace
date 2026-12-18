package sim

// The fake code host's webhooks (#4289): with the merge rules check loop on
// (Config.Checks), the server learns what changed from deliveries, as it
// does from GitHub, not from reading. The host notes a new head and a
// finished CI run on a pull request's branch; the run delivers them, signed
// as GitHub signs them, to the server's webhook address, once a step.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/mergepace/mergepace/internal/integration/sign"
)

// hookSecret signs the deliveries the server accepts.
const hookSecret = "sim-webhook-secret"

// hostEvent is one thing the host would send a webhook about.
type hostEvent struct {
	kind, action string // the event and its action
	repo, branch string
	sha          string
	conclude     string // a finished run's result
	pr           int    // the pull request, once known
	// main: a run of the default branch (a push), run its workflow run's
	// ID, attempt which attempt and at when the attempt was queued.
	main    bool
	run     int64
	attempt int
	at      time.Time
}

// noteEventLocked keeps ev for the run to deliver, with the number of the
// pull request whose branch it is (h.mu held). Bounded: a run that never
// takes them (no check loop) keeps none.
func (h *Host) noteEventLocked(r *repo, ev hostEvent) {
	if !h.hooks {
		return
	}
	for _, p := range r.pulls {
		if p.Branch == ev.branch && p.Closed == nil {
			ev.pr = p.Number
		}
	}
	if ev.pr == 0 && !ev.main {
		return // not on an open pull request: nothing to check
	}
	h.events = append(h.events, ev)
}

// takeEvents hands over the events noted since the last call.
func (h *Host) takeEvents() []hostEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.events
	h.events = nil
	return out
}

// deliverEvents sends the host's events to the first copy (the one GitHub
// has the address of; it passes what another copy leads).
func (s *runState) deliverEvents(ctx context.Context) error {
	if !s.cfg.Checks {
		return nil
	}
	lead := s.copies[0]
	events := s.host.takeEvents()
	if s.down {
		// The server was down for this step: GitHub doesn't send these
		// deliveries again, so only the reconcile at start can find what
		// they said (#3622).
		s.down, events = false, nil
	}
	for _, ev := range events {
		repo := jsonObj{"full_name": ev.repo, "default_branch": "main", "id": s.host.repoID(ev.repo)}
		pr := jsonObj{"number": ev.pr, "state": "open", "user": jsonObj{"login": agentLogin},
			"head": jsonObj{"ref": ev.branch, "sha": ev.sha}, "base": jsonObj{"ref": "main"}}
		body := jsonObj{"action": ev.action, "repository": repo}
		switch ev.kind {
		case "pull_request":
			body["pull_request"] = pr
		case "workflow_run":
			if ev.main {
				// A finished attempt of a run on main, as GitHub sends it
				// (a re-run keeps the run's ID and counts its attempt).
				body["workflow_run"] = jsonObj{"id": ev.run, "name": "ci", "head_sha": ev.sha, "head_branch": ev.branch, "conclusion": ev.conclude,
					"event": "push", "run_attempt": ev.attempt, "created_at": ev.at, "app": jsonObj{"id": 15368, "slug": "github-actions"}}
				break
			}
			body["workflow_run"] = jsonObj{"head_sha": ev.sha, "head_branch": ev.branch, "conclusion": ev.conclude, "event": "pull_request",
				"app": jsonObj{"id": 15368, "slug": "github-actions"},
				"pull_requests": []any{jsonObj{"number": ev.pr, "head": jsonObj{"ref": ev.branch},
					"base": jsonObj{"ref": "main", "repo": jsonObj{"url": s.host.URL() + "/repos/" + ev.repo}}}}}
		}
		raw, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, lead.api.URL+"/webhooks/github", bytes.NewReader(raw))
		if err != nil {
			return err
		}
		s.hookN++
		req.Header.Set("X-GitHub-Event", ev.kind)
		req.Header.Set("X-GitHub-Delivery", fmt.Sprintf("sim-%d", s.hookN))
		req.Header.Set("X-Hub-Signature-256", sign.Sign([]byte(hookSecret), raw))
		resp, err := lead.api.Client().Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
	}
	return nil
}
