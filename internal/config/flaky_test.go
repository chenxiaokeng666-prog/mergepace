package config

import (
	"os"
	"testing"
)

func TestRepoFlakyIssues(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, file string
		want       bool
	}{
		{"empty", "", false},
		{"no section", "alerts:\n  issue: true\n", false},
		{"on", FlakyIssuesLines, true},
		{"flow style", "flaky: {issues: true}\n", true},
		{"other keys of a newer file", "x: 1\nflaky:\n  later: 2\n  issues: true\n", true},
		{"off", "flaky:\n  issues: false\n", false},
		{"quoted isn't a bool", "flaky:\n  issues: \"true\"\n", false},
		{"not a bool", "flaky:\n  issues: maybe\n", false},
		{"broken yaml", "flaky: [\n", false},
	} {
		if got := RepoFlakyIssues([]byte(c.file)); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if RepoFlakyIssues(append([]byte(FlakyIssuesLines), make([]byte, maxRepoFile)...)) {
		t.Error("a file over the limit was read")
	}
}

func TestServerFileAcceptsFlaky(t *testing.T) {
	t.Parallel()
	p := t.TempDir() + "/" + FileName
	if err := writeFile(p, FlakyIssuesLines); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Flaky.Issues {
		t.Error("flaky.issues wasn't read")
	}
}

func writeFile(p, s string) error { return os.WriteFile(p, []byte(s), 0o600) }
