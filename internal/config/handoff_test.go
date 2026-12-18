package config

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// handoff.open_pull_request (#6213) is off unless the file says true; a
// value that isn't yes or no makes the file unreadable, which counts as
// off.
func TestHandoffOpenPullRequest(t *testing.T) {
	t.Parallel()
	if Default().Handoff.OpenPullRequest {
		t.Fatal("handoff.open_pull_request is on by default")
	}
	dir := t.TempDir()
	for i, tc := range []struct {
		body    string
		on, bad bool
	}{
		{body: "pace:\n  max_agents: 3\n"},
		{body: "handoff:\n  open_pull_request: false\n"},
		{body: "handoff:\n  open_pull_request: true\n", on: true},
		{body: "handoff:\n  open_pull_request: maybe\n", bad: true},
		{body: "handoff:\n  open_pull_requests: true\n", bad: true},
	} {
		p := filepath.Join(dir, strconv.Itoa(i)+".yml")
		if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load(p)
		if (err != nil) != tc.bad {
			t.Fatalf("%q: err %v", tc.body, err)
		}
		if err == nil && c.Handoff.OpenPullRequest != tc.on {
			t.Fatalf("%q: on %v, want %v", tc.body, c.Handoff.OpenPullRequest, tc.on)
		}
	}
}
