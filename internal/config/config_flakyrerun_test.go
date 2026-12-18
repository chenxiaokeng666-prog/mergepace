package config

import (
	"os"
	"path/filepath"
	"testing"
)

// ci.rerun_reported_flaky_on_pulls is read from the repository's own file
// only as the yes-or-no value true (#6561): anything else is off.
func TestRepoRerunReportedFlakyOnPulls(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, file string
		want       bool
	}{
		{"empty", "", false},
		{"other ci keys only", "ci:\n  runners: 4\n", false},
		{"the stopped setting alone", RerunStoppedOnPullsLines, false},
		{"the main setting alone", RerunFailedOnMainLines, false},
		{"on", RerunReportedFlakyOnPullsLines, true},
		{"flow style", "ci: {rerun_reported_flaky_on_pulls: true}\n", true},
		{"other keys of a newer file", "x: 1\nci:\n  later: 2\n  rerun_reported_flaky_on_pulls: true\n", true},
		{"off", "ci:\n  rerun_reported_flaky_on_pulls: false\n", false},
		{"quoted isn't a bool", "ci:\n  rerun_reported_flaky_on_pulls: \"true\"\n", false},
		{"not a bool", "ci:\n  rerun_reported_flaky_on_pulls: maybe\n", false},
		{"ci isn't a section", "ci: 3\n", false},
		{"broken yaml", "ci: [\n", false},
	} {
		if got := RepoRerunReportedFlakyOnPulls([]byte(c.file)); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if RepoRerunReportedFlakyOnPulls(append([]byte(RerunReportedFlakyOnPullsLines), make([]byte, maxRepoFile)...)) {
		t.Error("a file over the limit was read")
	}
	if RepoRerunStoppedOnPulls([]byte(RerunReportedFlakyOnPullsLines)) || RepoRerunFailedOnMain([]byte(RerunReportedFlakyOnPullsLines)) {
		t.Error("ci.rerun_reported_flaky_on_pulls turned another re-run setting on")
	}
}

func TestRerunReportedFlakyOnPullsOffByDefault(t *testing.T) {
	t.Parallel()
	if Default().CI.RerunReportedFlakyOnPulls {
		t.Error("ci.rerun_reported_flaky_on_pulls is on by default; it writes to the repository's CI")
	}
	p := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(p, []byte(RerunReportedFlakyOnPullsLines), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !c.CI.RerunReportedFlakyOnPulls {
		t.Error("ci.rerun_reported_flaky_on_pulls wasn't read from the server's file")
	}
	if c.CI.RerunStoppedOnPulls || c.CI.RerunFailedOnMain {
		t.Error("ci.rerun_reported_flaky_on_pulls turned another re-run setting on")
	}
	if err := os.WriteFile(p, []byte("ci:\n  rerun_reported_flaky_on_pulls: maybe\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(p); err == nil && c.CI.RerunReportedFlakyOnPulls {
		t.Error("a value that isn't true or false turned the re-run on")
	}
}
