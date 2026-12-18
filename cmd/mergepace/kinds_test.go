package main

import (
	"testing"

	"github.com/mergepace/mergepace/internal/agentrules/sources"
	githubqueue "github.com/mergepace/mergepace/internal/codehost/githubhost/mergequeue"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/mergequeue"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/launcher/claudecode"
	"github.com/mergepace/mergepace/internal/launcher/webhook"
)

// Every registered kind that takes a client gets the one shared client, so
// the per-host limit is shared and one Health records the launchers.
func TestLauncherKindsShareOneClient(t *testing.T) {
	if launcherClient == nil || launcherClient.Health == nil {
		t.Fatal("the shared launcher client has no Health")
	}
	for _, name := range []string{claudecode.Name, webhook.Name} {
		k, ok := launcher.KindFor(name)
		if !ok {
			t.Fatalf("kind %q isn't registered", name)
		}
		var c any
		switch k := k.(type) {
		case *claudecode.Kind:
			c = k.Client
		case *webhook.Kind:
			c = k.Client
		default:
			t.Fatalf("kind %q: unexpected type %T", name, k)
		}
		if c != launcherClient {
			t.Errorf("kind %q doesn't use the shared client", name)
		}
	}
}

// Confluence can be connected: it is in the registry the integrations
// page and API read, and it uses the shared doc source client.
func TestConfluenceIsConnectable(t *testing.T) {
	t.Parallel()
	c, ok := integration.Connectables().Lookup("confluence")
	if !ok {
		t.Fatal("confluence isn't in integration.Connectables()")
	}
	k, ok := c.(*sources.Confluence)
	if !ok || k.Client != docSourceClient {
		t.Errorf("confluence doesn't use the shared doc source client: %T", c)
	}
}

// The documented merge.queue value is a queue this server has, so Setup
// shows its row and not the "unknown queue" problem.
func TestRegisterMergeQueues(t *testing.T) {
	registerMergeQueues(nil)
	registerMergeQueues(nil) // twice must not panic
	q, ok := mergequeue.Queues().Lookup(githubqueue.GitHubName)
	if !ok || q.Event() != "merge_group" {
		t.Fatalf("github_merge_queue isn't registered: %v %v", q, ok)
	}
}
