package web

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// recentBuilderSite is builderSite with the builder's claim among the recent
// events too, as a claim given two hours ago is.
func recentBuilderSite(t *testing.T) (*Server, *prHost) {
	t.Helper()
	app, h := builderSite(t, 7)
	app.Events.Add(events.Event{At: time.Now(), Repo: "acme/app", Kind: events.ClaimGranted, Agent: "sam/builder-1", Task: "#3176", MakerID: 7, Maker: "sam"})
	return app, h
}

// A pull request an agent's account opened that says "Refs #N" names no task
// (#5172): Mergepace doesn't merge it, and says why where held merges show.
func TestMergepaceHoldsAPullRequestThatNamesNoClaimedTask(t *testing.T) {
	t.Parallel()

	app, h := recentBuilderSite(t)
	h.mu.Lock()
	h.body = "Refs #3176"
	h.mu.Unlock()
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 0 {
		t.Fatalf("merged %v", got)
	}
	if line := heldLine(t, app); !strings.Contains(line, unclaimedWhy) {
		t.Fatalf("held line %q doesn't say why", line)
	}
}

// An agent's branch (byAgent) with no claim is held with the reason too.
func TestMergepaceHoldsAnAgentBranchWithNoClaim(t *testing.T) {
	t.Parallel()

	app, h := unclaimedSite(t, true)
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 0 {
		t.Fatalf("merged %v", got)
	}
	if line := heldLine(t, app); !strings.Contains(line, unclaimedWhy) {
		t.Fatalf("held line %q doesn't say why", line)
	}
}

// Once the description names the claimed task, the next check merges it:
// nothing was marked tried, and the reason goes.
func TestMergepaceMergesOnceTheDescriptionNamesTheTask(t *testing.T) {
	t.Parallel()

	app, h := recentBuilderSite(t)
	h.mu.Lock()
	h.body = "Refs #3176"
	h.mu.Unlock()
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 0 {
		t.Fatalf("merged %v", got)
	}
	h.mu.Lock()
	h.body = "Part of #3176"
	h.mu.Unlock()
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); !reflect.DeepEqual(got, []string{"PUT squash abc123"}) {
		t.Fatalf("merges: %v", got)
	}
	if line := heldLine(t, app); strings.Contains(line, unclaimedWhy) {
		t.Fatalf("still held: %q", line)
	}
}

// A person's pull request with no claim in the repository gets no line, and
// the code host isn't asked about its author.
func TestMergepaceSaysNothingForAPersonsPullRequest(t *testing.T) {
	t.Parallel()

	app, h := unclaimedSite(t, true)
	h.mu.Lock()
	h.ref, h.author, h.authorID, h.body = "feature/mine", "sam", 7, "Refs #3176"
	h.headRepo, h.baseRepo = `{"full_name":"acme/app"}`, `{"full_name":"acme/app"}`
	h.mu.Unlock()
	ans := ownClaimAnswer()
	ans.tasks = []string{"feature/mine"}
	if app.unclaimedAgentPull(context.Background(), ans) {
		t.Fatal("a person's pull request would get the reason")
	}
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 0 {
		t.Fatalf("merged %v", got)
	}
	if line := heldLine(t, app); strings.Contains(line, unclaimedWhy) {
		t.Fatalf("held line %q", line)
	}
}
