package web

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/mergequeue"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/setupcheck"
)

// webQueue is a merge queue of the server's registry, for the tests.
type webQueue struct{}

func (webQueue) Name() string { return "web_test_queue" }
func (webQueue) Spec() integration.Spec {
	return integration.Spec{Name: "web_test_queue", Title: "Test queue", Area: mergequeue.Area, Docs: "docs/merge-queue.md"}
}
func (webQueue) Enqueue(context.Context, string, int, string) error { return nil }
func (webQueue) Event() string                                      { return "queue_event" }
func (webQueue) CIExample() string                                  { return "ci: [push, queue_event]" }
func (webQueue) Health(context.Context) error                       { return nil }
func (webQueue) Delivery(string, string) mergequeue.Delivery        { return mergequeue.NotQueue }
func (webQueue) QueuedPull(string) (int, string, bool)              { return 0, "", false }
func (webQueue) DequeueReason(string) (string, bool)                { return "", false }

func queueServer(queue string) *Server {
	reg := new(mergequeue.Registry)
	reg.Register(webQueue{})
	return &Server{Queues: reg, Router: &route.Router{ConfigFor: func(string) (config.Config, error) {
		var c config.Config
		c.Merge.Queue = queue
		return c, nil
	}}}
}

// With merge.queue on and nothing saved about CI and Mergepace's check
// running on the queue's events (no read per page view), the row says it
// couldn't check; with it off or not set there is no row.
func TestSetupMergeQueueRow(t *testing.T) {
	t.Parallel()
	row, ok := queueServer("web_test_queue").mergeQueueRow(context.Background(), "acme/app")
	if !ok || row.Key != setupcheck.KeyMergeQueue || row.State != setupcheck.Unknown {
		t.Fatalf("queue on: %+v, %v", row, ok)
	}
	if !strings.Contains(row.Title+row.Detail, "Test queue") {
		t.Errorf("row doesn't name the queue: %+v", row)
	}
	for _, q := range []string{"", "off"} {
		if row, ok := queueServer(q).mergeQueueRow(context.Background(), "acme/app"); ok {
			t.Errorf("merge.queue %q showed a row: %+v", q, row)
		}
	}
	if row, ok := (&Server{}).mergeQueueRow(context.Background(), "acme/app"); ok {
		t.Errorf("unreadable settings showed a row: %+v", row)
	}
}

// A name the server has no queue for is a problem naming the ones it has.
func TestSetupMergeQueueRowUnknownName(t *testing.T) {
	t.Parallel()
	row, ok := queueServer("nope_queue").mergeQueueRow(context.Background(), "acme/app")
	if !ok || row.State != setupcheck.Problem || row.Problem != setupcheck.ProblemMergeQueueUnknown {
		t.Fatalf("got %+v, %v", row, ok)
	}
	if !strings.Contains(row.Detail, `"nope_queue"`) {
		t.Errorf("detail %q", row.Detail)
	}
}

// The adapter's example, not the core, carries the host's syntax.
func TestSetupMergeQueueFactsFromAdapter(t *testing.T) {
	t.Parallel()
	f, ok := queueServer("web_test_queue").mergeQueueFacts(context.Background(), "acme/app")
	if f.Host != hostName {
		t.Errorf("host %q, want the code host's name %q", f.Host, hostName)
	}
	if !ok || f.Event != "queue_event" || f.Example != "ci: [push, queue_event]" || f.CI != setupcheck.NotRead || f.OwnCheck != setupcheck.NotRead {
		t.Fatalf("got %+v, %v", f, ok)
	}
}

// queueCISetup is a Setup source with the saved answer to whether CI runs
// on the queue's event; it records what it was asked.
type queueCISetup struct {
	ci    setupcheck.Check
	mu    sync.Mutex
	asked []string
}

func (q *queueCISetup) Latest(string) ([]setupcheck.Row, time.Time, bool) {
	return nil, time.Time{}, false
}
func (q *queueCISetup) MergeQueueCI(_ context.Context, repo, event string) setupcheck.Check {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.asked = append(q.asked, repo+" "+event)
	return q.ci
}

// The row takes whether CI runs on the queue's event from what the Setup
// check saved, asked with the adapter's event name: CI that doesn't is a
// problem saying what to add; CI that does still waits on Mergepace's own
// check (#4791), so the row says it couldn't check, never done.
func TestSetupMergeQueueRowSavedCI(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := queueServer("web_test_queue")
	src := &queueCISetup{ci: setupcheck.No}
	s.Setup = src
	row, ok := s.mergeQueueRow(ctx, "acme/app")
	if !ok || row.State != setupcheck.Problem || row.Problem != setupcheck.ProblemMergeQueueMissing {
		t.Fatalf("CI not on the event: %+v, %v", row, ok)
	}
	if !strings.Contains(row.Title+row.Detail, "ci: [push, queue_event]") {
		t.Errorf("row doesn't say what to add: %+v", row)
	}
	if fmt.Sprint(src.asked) != "[acme/app queue_event]" {
		t.Errorf("asked %v", src.asked)
	}
	src.ci = setupcheck.Yes
	if f, _ := s.mergeQueueFacts(ctx, "acme/app"); f.CI != setupcheck.Yes || f.OwnCheck != setupcheck.NotRead {
		t.Fatalf("CI on the event: %+v", f)
	}
	if row, _ := s.mergeQueueRow(ctx, "acme/app"); row.State != setupcheck.Unknown {
		t.Fatalf("CI on the event, own check unknown: %+v", row)
	}
	// Off, or a queue the server doesn't have: nothing is asked.
	src.asked = nil
	for _, q := range []string{"", "off", "nope_queue"} {
		o := queueServer(q)
		o.Setup = src
		o.mergeQueueRow(ctx, "acme/app")
	}
	if len(src.asked) != 0 {
		t.Errorf("asked with no queue: %v", src.asked)
	}
}

// The Setup check reads the workflow files with the queue's event while
// merge.queue names a queue the server has.
func TestMergeQueueEvent(t *testing.T) {
	t.Parallel()
	if ev, on := queueServer("web_test_queue").MergeQueueEvent("acme/app"); !on || ev != "queue_event" {
		t.Errorf("queue on: %q %v", ev, on)
	}
	// With no queue, the Setup check reads CI for the merge train's branches
	// instead (#5869): the same read, with the train's event.
	for _, q := range []string{"", "off", "nope_queue"} {
		if ev, on := queueServer(q).MergeQueueEvent("acme/app"); !on || ev != mergequeue.TrainCIEvent {
			t.Errorf("merge.queue %q: %q %v, want the train's event", q, ev, on)
		}
	}
	if _, on := (&Server{}).MergeQueueEvent("acme/app"); on {
		t.Error("unreadable settings: on")
	}
}

// The Setup check's file lists come from the tree cache the pages share:
// none kept yet, and none read without a code host.
func TestSetupTreesWithoutHost(t *testing.T) {
	t.Parallel()
	kept, read := (&Server{Now: time.Now}).SetupTrees()
	if _, ok := kept("acme/app"); ok {
		t.Error("a list kept before any read")
	}
	if _, ok := read(context.Background(), "acme/app"); ok {
		t.Error("a list read without a code host")
	}
}

// ownCheckSetup is a Setup source with the saved answers to whether CI
// and Mergepace's own check run on the queue's event (#4791); it counts
// the reads it is asked for.
type ownCheckSetup struct {
	queueCISetup
	own     setupcheck.Check
	link    codehost.Link
	needed  int
	changed int
}

func (o *ownCheckSetup) OwnCheckEvent(_ context.Context, event string) setupcheck.Check {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.asked = append(o.asked, "own "+event)
	return o.own
}
func (o *ownCheckSetup) OwnCheckLink(context.Context) (codehost.Link, bool) {
	return o.link, o.link.URL != ""
}
func (o *ownCheckSetup) OwnCheckNeeded() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.needed++
}
func (o *ownCheckSetup) OwnCheckChanged() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.changed++
}

// Mergepace's own check, as saved for the server: getting the queue's
// event (with CI on it) is done; not getting it is a problem saying what
// to turn on, with the install's page for whoever runs the server; not
// read yet (or refused) is unknown, never done. A page view asks for no
// read.
func TestSetupMergeQueueOwnCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := queueServer("web_test_queue")
	settings := codehost.Link{Text: "Open the app's settings", URL: "https://host.example/settings/apps/mp/permissions"}
	src := &ownCheckSetup{queueCISetup: queueCISetup{ci: setupcheck.Yes}, own: setupcheck.Yes, link: settings}
	s.Setup = src

	row, link, ok := s.mergeQueueSetup(ctx, "acme/app", true)
	if !ok || row.State != setupcheck.Done || link.URL != "" {
		t.Fatalf("own check gets the event: %+v %+v %v", row, link, ok)
	}

	src.own = setupcheck.No
	row, link, ok = s.mergeQueueSetup(ctx, "acme/app", true)
	if !ok || row.State != setupcheck.Problem || row.Problem != setupcheck.ProblemMergeQueueMissing {
		t.Fatalf("own check doesn't get the event: %+v %v", row, ok)
	}
	if !strings.Contains(row.Detail, "queue_event") || !strings.Contains(row.Detail, CheckName) {
		t.Errorf("row doesn't say what to turn on: %q", row.Detail)
	}
	if link != settings {
		t.Errorf("admin link %+v", link)
	}
	links := cardActions("https://host.example", "acme/app", "", row, setupCan{Admin: true, OwnCheck: link})
	if len(links) != 1 || links[0].Href != settings.URL || !strings.HasPrefix(links[0].Text, settings.Text) {
		t.Errorf("card links %+v", links)
	}
	// Someone who doesn't run the server gets no link to its install.
	if _, link, _ := s.mergeQueueSetup(ctx, "acme/app", false); link.URL != "" {
		t.Errorf("non-admin link %+v", link)
	}
	if strings.Contains(row.Detail, "Ask whoever runs") {
		t.Errorf("an admin was told to ask the admin: %q", row.Detail)
	}
	if r, _, _ := s.mergeQueueSetup(ctx, "acme/app", false); !strings.Contains(r.Detail, "Ask whoever runs your Mergepace server") {
		t.Errorf("non-admin isn't told who can fix it: %q", r.Detail)
	}
	if links := cardActions("https://host.example", "acme/app", "", row, setupCan{}); len(links) != 0 {
		t.Errorf("card links without the link: %+v", links)
	}

	src.own = setupcheck.NotRead
	if row, link, _ := s.mergeQueueSetup(ctx, "acme/app", true); row.State != setupcheck.Unknown || link.URL != "" {
		t.Fatalf("own check not read: %+v %+v", row, link)
	}
	if f, _ := s.mergeQueueFacts(ctx, "acme/app"); f.OwnCheck != setupcheck.NotRead {
		t.Fatalf("facts %+v", f)
	}

	// None of the page's reads asks the code host.
	if src.needed != 0 || src.changed != 0 {
		t.Errorf("a page view asked for a read: needed %d, changed %d", src.needed, src.changed)
	}
	// Off, or a queue the server doesn't have: the own check isn't asked.
	src.asked = nil
	for _, q := range []string{"", "off", "nope_queue"} {
		o := queueServer(q)
		o.Setup = src
		o.mergeQueueSetup(ctx, "acme/app", true)
	}
	if len(src.asked) != 0 {
		t.Errorf("asked with no queue: %v", src.asked)
	}
}

// The Setup check asks for the server's one read only while a repository
// sets merge.queue to a queue the server has.
func TestMergeQueueEventAsksOwnCheck(t *testing.T) {
	t.Parallel()
	for _, q := range []string{"", "off", "nope_queue"} {
		src := &ownCheckSetup{}
		s := queueServer(q)
		s.Setup = src
		s.MergeQueueEvent("acme/app")
		if src.needed != 0 {
			t.Errorf("merge.queue %q asked for a read", q)
		}
	}
	src := &ownCheckSetup{}
	s := queueServer("web_test_queue")
	s.Setup = src
	if _, on := s.MergeQueueEvent("acme/app"); !on || src.needed != 1 || src.changed != 0 {
		t.Errorf("queue on: on %v, needed %d, changed %d", on, src.needed, src.changed)
	}
}
