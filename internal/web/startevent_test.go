package web

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/launcher/startevent"
	"github.com/mergepace/mergepace/internal/settings"
)

// startFiles is a repository's .mergepace.yml on its default branch, as
// the code host answers: head moves on a push; down makes every read fail.
type startFiles struct {
	mu          sync.Mutex
	head, file  string
	found, down bool
	heads, read int
}

func (f *startFiles) DefaultHead(ctx context.Context, _, _ string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heads++
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if f.down {
		return "", "", errors.New("down")
	}
	return "main", f.head, nil
}

func (f *startFiles) ReadFile(context.Context, string, string, string, string) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.read++
	if f.down {
		return nil, false, errors.New("down")
	}
	return []byte(f.file), f.found, nil
}

func (f *startFiles) set(head, file string, found bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.head, f.file, f.found = head, file, found
}

func (f *startFiles) calls() (heads, read int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.heads, f.read
}

// startHost is a code host whose workflow file exists and whose dispatches
// are counted.
type startHost struct {
	mu         sync.Mutex
	dispatched int
}

func (h *startHost) Dispatch(context.Context, string, string, map[string]string) (launcher.Outcome, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dispatched++
	return launcher.Outcome{Result: launcher.ResultSent, Detail: "started"}, nil
}

func (h *startHost) HasWorkflow(context.Context, string, string) (bool, error) { return true, nil }

// startEventApp is a server whose start event kind is wired as the server
// wires it (Enabled: StartEventOn), with the server's own file off, a
// repository file the test sets and a clock it moves.
func startEventApp(t *testing.T) (*Server, *startFiles, *startevent.Kind, *startHost, *time.Time) {
	t.Helper()
	_, app, _ := mergeSite(t)
	now := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	files := &startFiles{head: "h1"}
	app.RepoFiles = files
	host := &startHost{}
	return app, files, &startevent.Kind{Host: host, Enabled: app.StartEventOn}, host, &now
}

const startEventOff = "The start event is off for acme/app"

// #1476: the repository's own .mergepace.yml turning launch.start_event on
// is enough (the server's file off): a launcher can be added and starts.
// Off, missing, invalid or any value but true: refused with "The start
// event is off".
func TestStartEventFromRepositoryFile(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	l := launcher.Launcher{Repo: "acme/app", Kind: startevent.Name, URL: "mergepace.yml"}
	req := launcher.Request{Repo: "acme/app", Role: launcher.RoleBuilder, StartID: "s-00000000a1", Reason: "test"}
	for _, c := range []struct {
		name, file string
		found, on  bool
	}{
		{"on", "launch:\n  start_event: true\n", true, true},
		{"on among other keys", "tasks:\n  label: agent\nlaunch:\n  start_event: True\n", true, true},
		{"off", "launch:\n  start_event: false\n", true, false},
		{"not a boolean", "launch:\n  start_event: \"true\"\n", true, false},
		{"yes isn't true", "launch:\n  start_event: yes\n", true, false},
		{"no launch section", "tasks:\n  label: agent\n", true, false},
		{"invalid", "launch: [start_event: true\n", true, false},
		{"no file", "", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			app, files, kind, host, _ := startEventApp(t)
			files.set("h1", c.file, c.found)
			if got := app.StartEventOn(context.Background(), "acme/app"); got != c.on {
				t.Fatalf("StartEventOn: %v, want %v", got, c.on)
			}
			err := kind.CheckTarget(ctx, "acme/app", "mergepace.yml")
			_, serr := kind.Start(ctx, l, "", req)
			if c.on {
				if err != nil || serr != nil || host.dispatched != 1 {
					t.Fatalf("on: add %v, start %v, dispatched %d", err, serr, host.dispatched)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), startEventOff) || serr == nil || !strings.Contains(serr.Error(), startEventOff) || host.dispatched != 0 {
				t.Fatalf("off: add %v, start %v, dispatched %d", err, serr, host.dispatched)
			}
		})
	}
}

// The server's own file (as each repository's settings read it) still
// turns it on, with no repository file and without reading one.
func TestStartEventFromServerFile(t *testing.T) {
	t.Parallel()

	app, files, kind, _, _ := startEventApp(t)
	files.set("h1", "", false)
	if app.StartEventOn(context.Background(), "acme/app") {
		t.Fatal("on with neither file")
	}
	cfg := app.Settings.Base
	cfg.Launch.StartEvent = true
	app.Settings = &settings.Store{Base: cfg}
	app.Router.ConfigFor = byName(app.Settings)
	heads, _ := files.calls()
	if err := kind.CheckTarget(context.Background(), "acme/app", "mergepace.yml"); err != nil {
		t.Fatalf("server file on: %v", err)
	}
	if h, _ := files.calls(); h != heads {
		t.Errorf("the repository's file was read though the server's file turns it on")
	}
}

// The repository's file is read once and kept: further checks within
// statusIssueFresh ask nothing; after it, only the default branch's head
// is asked, and the file is read again only when the head moved. A push
// that changes the file (forgetHead, from labelAfterPush) is seen at once.
func TestStartEventCachedAndPushSeen(t *testing.T) {
	t.Parallel()

	app, files, _, _, now := startEventApp(t)
	files.set("h1", "launch:\n  start_event: true\n", true)
	for range 5 {
		if !app.StartEventOn(context.Background(), "acme/app") {
			t.Fatal("off")
		}
	}
	if heads, read := files.calls(); heads != 1 || read != 1 {
		t.Fatalf("calls within the window: %d heads, %d reads, want 1 and 1", heads, read)
	}
	*now = now.Add(statusIssueFresh)
	if !app.StartEventOn(context.Background(), "acme/app") {
		t.Fatal("off after the window")
	}
	if heads, read := files.calls(); heads != 2 || read != 1 {
		t.Fatalf("after the window: %d heads, %d reads, want 2 and 1", heads, read)
	}

	// A push turns it off: seen at once, without waiting for the window.
	files.set("h2", "launch:\n  start_event: false\n", true)
	app.forgetHead("acme/app")
	if app.StartEventOn(context.Background(), "acme/app") {
		t.Fatal("still on after a push turned it off")
	}
}

// A read that fails counts as off, even when an earlier read said on
// (fail closed), and on again once it can be read.
func TestStartEventUnreadableIsOff(t *testing.T) {
	t.Parallel()

	app, files, kind, _, now := startEventApp(t)
	files.set("h1", "launch:\n  start_event: true\n", true)
	if !app.StartEventOn(context.Background(), "acme/app") {
		t.Fatal("off")
	}
	files.mu.Lock()
	files.down = true
	files.mu.Unlock()
	*now = now.Add(statusIssueFresh)
	if err := kind.CheckTarget(context.Background(), "acme/app", "mergepace.yml"); err == nil || !strings.Contains(err.Error(), startEventOff) {
		t.Fatalf("unreadable: %v", err)
	}
	app.forgetHead("acme/app")
	if app.StartEventOn(context.Background(), "acme/app") {
		t.Fatal("on without any read")
	}
	files.mu.Lock()
	files.down = false
	files.mu.Unlock()
	if !app.StartEventOn(context.Background(), "acme/app") {
		t.Fatal("off once readable again")
	}
	// Without a way to read repository files: off.
	app.RepoFiles = nil
	if app.StartEventOn(context.Background(), "acme/app") {
		t.Fatal("on without RepoFiles")
	}
}

// #1477 item 11: the read follows the caller's context: a cancelled start
// or request reads nothing, and counts as off.
func TestStartEventFollowsTheCallersContext(t *testing.T) {
	t.Parallel()

	app, files, kind, host, _ := startEventApp(t)
	files.set("h1", "launch:\n  start_event: true\n", true)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if app.StartEventOn(ctx, "acme/app") {
		t.Fatal("on with a cancelled context and nothing read")
	}
	l := launcher.Launcher{Repo: "acme/app", Kind: startevent.Name, URL: "mergepace.yml"}
	req := launcher.Request{Repo: "acme/app", Role: launcher.RoleBuilder, StartID: "s-00000000a2", Reason: "test"}
	if _, err := kind.Start(ctx, l, "", req); err == nil || host.dispatched != 0 {
		t.Fatalf("a cancelled start: %v, dispatched %d", err, host.dispatched)
	}
	if !app.StartEventOn(context.Background(), "acme/app") {
		t.Fatal("off with a live context")
	}
}

// #1477 item 10: a push that changes .mergepace.yml drops the kept read
// even on a server that can't make labels (no GitHub client), and a push
// that removes the file does too.
func TestPushDropsTheKeptReadWithoutLabels(t *testing.T) {
	t.Parallel()

	for _, c := range []webhookCommit{{Modified: []string{".mergepace.yml"}}, {Removed: []string{".mergepace.yml"}}} {
		app, files, _, _, _ := startEventApp(t)
		app.GitHub = nil
		files.set("h1", "launch:\n  start_event: true\n", true)
		if !app.StartEventOn(context.Background(), "acme/app") {
			t.Fatal("off")
		}
		files.set("h2", "", false)
		app.labelAfterPush("acme/app", []webhookCommit{{Modified: []string{"README.md"}}})
		if !app.StartEventOn(context.Background(), "acme/app") {
			t.Fatal("a push that didn't touch the file dropped the read")
		}
		app.labelAfterPush("acme/app", []webhookCommit{c})
		waitUntil(t, fmt.Sprintf("%+v: the read to drop after the push", c), func() bool {
			return !app.StartEventOn(context.Background(), "acme/app")
		})
	}
}
