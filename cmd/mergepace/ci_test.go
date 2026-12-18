package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/cigate"
	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/github"
)

func TestDetectPullRequestUsesHeadNotMergeCommit(t *testing.T) {
	ev := filepath.Join(t.TempDir(), "event.json")
	if err := os.WriteFile(ev, []byte(`{"pull_request":{"head":{"ref":"claude/x","sha":"abc123","repo":{"full_name":"acme/app"}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_ACTIONS", "") // the tests themselves may run on Actions
	t.Setenv("GITHUB_REPOSITORY", "acme/app")
	t.Setenv("GITHUB_EVENT_NAME", "pull_request")
	t.Setenv("GITHUB_EVENT_PATH", ev)
	t.Setenv("GITHUB_REF_NAME", "12/merge")
	t.Setenv("GITHUB_SHA", "mergecommit")
	if e := detect(); e.branch != "claude/x" || e.sha != "abc123" || e.skipReason != "" {
		t.Fatalf("got %+v, want claude/x abc123", e)
	}
}

func TestDetectPushAndOtherCI(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("GITHUB_EVENT_NAME", "push")
	t.Setenv("GITHUB_REF_NAME", "main")
	t.Setenv("GITHUB_SHA", "def456")
	if e := detect(); e.branch != "main" || e.sha != "def456" {
		t.Fatalf("got %+v", e)
	}
	t.Setenv("GITHUB_EVENT_NAME", "")
	t.Setenv("GITHUB_REF_NAME", "")
	t.Setenv("GITHUB_SHA", "")
	t.Setenv("CI_COMMIT_REF_NAME", "feature")
	t.Setenv("CI_COMMIT_SHA", "789")
	if e := detect(); e.branch != "feature" || e.sha != "789" {
		t.Fatalf("GitLab vars: got %+v", e)
	}
}

func TestEmitWritesGitHubOutput(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("GITHUB_OUTPUT", out)
	emit(false)
	b, _ := os.ReadFile(out)
	if string(b) != "run=false\n" {
		t.Fatalf("got %q", b)
	}
}

func TestDetectNeverGates(t *testing.T) {
	dir := t.TempDir()
	fork := filepath.Join(dir, "fork.json")
	os.WriteFile(fork, []byte(`{"pull_request":{"head":{"ref":"main","sha":"abc","repo":{"full_name":"someone/app"}}}}`), 0o600)
	gone := filepath.Join(dir, "gone.json")
	os.WriteFile(gone, []byte(`{"pull_request":{"head":{"ref":"main","sha":"abc","repo":null}}}`), 0o600)
	cases := map[string]map[string]string{
		"fork":         {"GITHUB_EVENT_NAME": "pull_request", "GITHUB_EVENT_PATH": fork},
		"deleted fork": {"GITHUB_EVENT_NAME": "pull_request", "GITHUB_EVENT_PATH": gone},
		"no payload":   {"GITHUB_EVENT_NAME": "pull_request", "GITHUB_EVENT_PATH": filepath.Join(dir, "missing.json")},
		"tag":          {"GITHUB_EVENT_NAME": "push", "GITHUB_REF_TYPE": "tag"},
		"re-run":       {"GITHUB_EVENT_NAME": "push", "GITHUB_RUN_ATTEMPT": "2"},
		"schedule":     {"GITHUB_EVENT_NAME": "schedule"},
		"manual":       {"GITHUB_EVENT_NAME": "workflow_dispatch"},
		"queue":        {"GITHUB_EVENT_NAME": "merge_group"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GITHUB_ACTIONS", "true")
			t.Setenv("GITHUB_REPOSITORY", "acme/app")
			t.Setenv("GITHUB_RUN_ATTEMPT", "1")
			t.Setenv("GITHUB_REF_TYPE", "branch")
			for k, v := range env {
				t.Setenv(k, v)
			}
			if e := detect(); e.skipReason == "" {
				t.Fatalf("%s run was gated", name)
			}
		})
	}
}

func TestBadFlagsRunAsUsual(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("GITHUB_OUTPUT", out)
	if code := runCI([]string{"--no-such-flag"}); code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
	if b, _ := os.ReadFile(out); string(b) != "run=true\n" {
		t.Fatalf("got %q, want run=true", b)
	}
}

func TestMissingConfigRunsAsUsual(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	t.Setenv("GITHUB_OUTPUT", out)
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("GITHUB_EVENT_NAME", "push")
	missing := filepath.Join(dir, "nope.yml")

	// Capture stderr for the message.
	errFile, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = errFile
	code := runCI([]string{"--config", missing})
	os.Stderr = old
	errFile.Close()

	if code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
	if b, _ := os.ReadFile(out); string(b) != "run=true\n" {
		t.Fatalf("got %q, want run=true", b)
	}
	b, _ := os.ReadFile(errFile.Name())
	if want := missing + " doesn't exist. Check the path, or leave out --config to use .mergepace.yml if present."; !strings.Contains(string(b), want) {
		t.Fatalf("stderr %q, want it to say %q", b, want)
	}
}

func TestEmitWarnsWhenOutputUnwritable(t *testing.T) {
	t.Setenv("GITHUB_OUTPUT", filepath.Join(t.TempDir(), "missing-dir", "out"))
	if code := emit(true); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// --help prints the help and exits 0 without running the step.
func TestHelpExitsCleanly(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("GITHUB_OUTPUT", out)
	if code := runCI([]string{"--help"}); code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
	if b, err := os.ReadFile(out); err == nil {
		t.Fatalf("--help wrote %q: it should only print the help", b)
	}
}

// --settle's help shows one default, in words, and --settle 0 still means
// "no wait" over the settings file's value.
func TestCISettleHelpAndZero(t *testing.T) {
	src := readSource(t, "ci.go")
	if !strings.Contains(src, `fs.Int("settle", 0, "seconds to wait before checking; without it, ci.settle_seconds`) {
		t.Error("--settle should have a zero flag default and say its default in words once")
	}
	if !strings.Contains(src, "fs.Visit(") {
		t.Error("--settle 0 must be told apart from no --settle")
	}
}

func TestCISourceTurnsNotFoundIntoCodehostErrNotFound(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/app/branches/broken" {
			http.Error(w, `{"message":"Validation Failed"}`, http.StatusUnprocessableEntity)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	src := ciSource{&github.Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}}
	ctx := context.Background()

	_, err := src.BranchHead(ctx, "acme", "app", "gone")
	var ge *github.Error
	if !errors.Is(err, codehost.ErrNotFound) || !errors.As(err, &ge) || ge.Status != http.StatusNotFound {
		t.Fatalf("404: got %v, want codehost.ErrNotFound wrapping GitHub's 404", err)
	}
	d, err := cigate.Decide(ctx, src, cigate.Input{Repo: "acme/app", Branch: "gone", SHA: "aaaaaaa1"})
	if err != nil || !d.Run || !strings.Contains(d.Reason, "Can't see branch gone here (a fork?)") {
		t.Errorf("404 in Decide: got %+v %v, want run with the fork message", d, err)
	}

	if _, err := src.BranchHead(ctx, "acme", "app", "broken"); err == nil || errors.Is(err, codehost.ErrNotFound) {
		t.Fatalf("422: got %v, want an error that isn't codehost.ErrNotFound", err)
	}
	d, err = cigate.Decide(ctx, src, cigate.Input{Repo: "acme/app", Branch: "broken", SHA: "aaaaaaa1"})
	if err != nil || !d.Run || !strings.Contains(d.Reason, "Couldn't read the branch") {
		t.Errorf("422 in Decide: got %+v %v, want run with the read message", d, err)
	}
}
