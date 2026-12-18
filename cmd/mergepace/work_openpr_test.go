package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// bareOrigin makes a bare repository with one commit on its default branch,
// so a clone of it has an origin and an origin/HEAD. It returns its path.
func bareOrigin(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git isn't installed")
	}
	seed := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	run(seed, "init", "--quiet", "-b", "main", seed)
	os.WriteFile(filepath.Join(seed, "README"), []byte("seed\n"), 0o600)
	run(seed, "add", "README")
	run(seed, "commit", "--quiet", "-m", "seed")
	bare := filepath.Join(t.TempDir(), "origin.git")
	run(seed, "clone", "--quiet", "--bare", seed, bare)
	return bare
}

// cloneOf clones bare into a fresh start folder and returns it, set up with
// a git name and email so commits work.
func cloneOf(t *testing.T, bare string) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	if out, err := exec.Command("git", "clone", "--quiet", bare, dir).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v: %s", err, out)
	}
	run("config", "user.name", "worker")
	run("config", "user.email", "worker@x")
	return dir
}

func branches(t *testing.T, bare string) string {
	t.Helper()
	out, err := exec.Command("git", "--git-dir="+bare, "for-each-ref", "--format=%(refname:short)", "refs/heads").CombinedOutput()
	if err != nil {
		t.Fatalf("for-each-ref: %v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// openPR commits what the agent left, pushes a branch of the start's own and
// runs the person's command, with the branch, base, title and body in its
// environment. The default branch is never pushed.
func TestOpenPR(t *testing.T) {
	t.Parallel()
	bare := bareOrigin(t)
	dir := cloneOf(t, bare)
	os.WriteFile(filepath.Join(dir, "new.txt"), []byte("work\n"), 0o600)
	seen := filepath.Join(t.TempDir(), "env")
	cmd := "printf '%s\\n' \"$MERGEPACE_BRANCH\" \"$MERGEPACE_BASE\" \"$MERGEPACE_PR_TITLE\" \"$MERGEPACE_PR_BODY\" > " + seen
	var out strings.Builder
	err := openPR(context.Background(), dir, prRequest{repo: "acme/app", startID: "s-0000abcd", task: "#12", title: "Fix the thing", command: cmd}, &out)
	if err != nil {
		t.Fatalf("openPR: %v\n%s", err, out.String())
	}
	if b := branches(t, bare); b != "main\nbuilder/s-0000abcd" && b != "builder/s-0000abcd\nmain" {
		t.Fatalf("pushed branches %q, want main and the start's branch", b)
	}
	env := strings.TrimSpace(string(mustRead(t, seen)))
	want := "builder/s-0000abcd\nmain\nFix the thing\nCloses #12\n\nOpened by mergepace work for start s-0000abcd."
	if env != want {
		t.Fatalf("command env:\n%q\nwant:\n%q", env, want)
	}
}

// A run that changed nothing opens no pull request and pushes no branch.
func TestOpenPRNothingChanged(t *testing.T) {
	t.Parallel()
	bare := bareOrigin(t)
	dir := cloneOf(t, bare)
	ran := false
	cmd := "touch " + filepath.Join(t.TempDir(), "x")
	var out strings.Builder
	if err := openPR(context.Background(), dir, prRequest{repo: "acme/app", startID: "s-0000abcd", command: cmd}, &out); err != nil {
		t.Fatalf("openPR: %v", err)
	}
	_ = ran
	if branches(t, bare) != "main" {
		t.Fatalf("a branch was pushed though nothing changed: %q", branches(t, bare))
	}
	if !strings.Contains(out.String(), "changed nothing") {
		t.Fatalf("out %q", out.String())
	}
}

// A command that fails leaves the branch pushed and says to open the pull
// request by hand.
func TestOpenPRCommandFails(t *testing.T) {
	t.Parallel()
	bare := bareOrigin(t)
	dir := cloneOf(t, bare)
	os.WriteFile(filepath.Join(dir, "new.txt"), []byte("work\n"), 0o600)
	var out strings.Builder
	err := openPR(context.Background(), dir, prRequest{repo: "acme/app", startID: "s-0000abcd", command: "exit 3"}, &out)
	if err == nil || !strings.Contains(err.Error(), "was pushed") {
		t.Fatalf("want a pushed-but-command-failed error, got %v", err)
	}
	if branches(t, bare) != "main\nbuilder/s-0000abcd" && branches(t, bare) != "builder/s-0000abcd\nmain" {
		t.Fatalf("the branch wasn't pushed: %q", branches(t, bare))
	}
}

// A folder that isn't a clone with an origin is refused, with --clone named.
func TestOpenPRNoOrigin(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git isn't installed")
	}
	dir := t.TempDir()
	exec.Command("git", "init", "--quiet", dir).Run()
	err := openPR(context.Background(), dir, prRequest{repo: "acme/app", startID: "s-1", command: "true"}, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "--clone") {
		t.Fatalf("want a no-origin error naming --clone, got %v", err)
	}
}

// The pull request body closes an issue number and otherwise doesn't.
func TestPRBody(t *testing.T) {
	t.Parallel()
	if b := (prRequest{task: "#42", startID: "s-1"}).body(); !strings.HasPrefix(b, "Closes #42") {
		t.Fatalf("issue body %q", b)
	}
	if b := (prRequest{task: "fix-login", startID: "s-1"}).body(); strings.Contains(b, "Closes") || !strings.Contains(b, "fix-login") {
		t.Fatalf("named-task body %q", b)
	}
	if b := (prRequest{startID: "s-1"}).body(); strings.Contains(b, "Closes") {
		t.Fatalf("no-task body %q", b)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// --open-pr needs --clone (the worker needs a clone to push from).
func TestOpenPRNeedsClone(t *testing.T) {
	err := runWork([]string{"--once", "--agent", "claude", "--open-pr", "gh pr create"})
	if err == nil || !strings.Contains(err.Error(), "--clone") {
		t.Fatalf("want --open-pr to need --clone, got %v", err)
	}
}

// A plain run gets the task both on stdin and in the file
// MERGEPACE_PROMPT_FILE names; the file is beside the start's folder and is
// gone after the run.
func TestRunOnePromptFile(t *testing.T) {
	t.Parallel()
	var pf, stdinGot string
	w := &workCmd{key: workerKey{Server: "http://x"}, agent: "./a", tiers: map[string]string{"standard": ""},
		dir: t.TempDir(), out: io.Discard}
	w.run = func(ctx context.Context, _, env []string, stdin string, _ io.Writer) error {
		stdinGot = stdin
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "MERGEPACE_PROMPT_FILE="); ok {
				pf = v
			}
		}
		return nil
	}
	if err := w.runOne(context.Background(), "acme/app", "w-s-1", "tok", "s-0000abcd", "standard", "do it", "#1", ""); err != nil {
		t.Fatal(err)
	}
	if stdinGot != "do it"+commandsLine {
		t.Fatalf("stdin %q", stdinGot)
	}
	if b, err := os.ReadFile(pf); err == nil || !os.IsNotExist(err) {
		t.Fatalf("the task file is left behind at %q (%q, %v)", pf, b, err)
	}
	if !strings.HasSuffix(pf, promptSuffix) {
		t.Fatalf("prompt file %q doesn't end with %q", pf, promptSuffix)
	}
}
