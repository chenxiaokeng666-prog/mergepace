package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRepoAlerts(t *testing.T) {
	for _, c := range []struct {
		name, file string
		want       bool
		err        bool
	}{
		{"empty", "", false, false},
		{"no section", "merge:\n  preset: careful\n", false, false},
		{"on", StatusIssueLines, true, false},
		{"flow style", "alerts: {issue: true}\n", true, false},
		{"off", "alerts:\n  issue: false\n", false, false},
		{"other keys of a newer file", "something_new: 3\nalerts:\n  issue: true\n", true, false},
		{"not a bool", "alerts:\n  issue: maybe\n", false, true},
		{"unknown alerts key", "alerts:\n  isue: true\n", false, true},
		{"not a mapping", "alerts: true\n", false, true},
		{"broken yaml", "alerts: [\n", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, err := RepoAlerts([]byte(c.file))
			if (err != nil) != c.err {
				t.Fatalf("err = %v, want error %v", err, c.err)
			}
			if a.Issue != c.want {
				t.Errorf("Issue = %v, want %v", a.Issue, c.want)
			}
		})
	}
	if _, err := RepoAlerts(make([]byte, maxRepoFile+1)); err == nil {
		t.Error("a file over the limit was read")
	}
}

// The server's own file accepts the section (so one file can be both),
// and it stays the server's to ignore.
func TestServerFileAcceptsAlerts(t *testing.T) {
	p := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(p, []byte(StatusIssueLines), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Alerts.Issue {
		t.Error("alerts.issue wasn't read")
	}
}
