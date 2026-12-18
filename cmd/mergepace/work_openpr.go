package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// promptSuffix ends the name of the file beside a start's folder that holds
// its task text (MERGEPACE_PROMPT_FILE), so it is never inside the folder a
// commit could pick up.
const promptSuffix = ".prompt"

// writePromptFile writes the start's task text beside its folder dir, private
// to this user, for agents that read a file rather than stdin. The caller
// removes it after the run.
func writePromptFile(dir, prompt string) (string, error) {
	path := dir + promptSuffix
	if err := os.WriteFile(path, []byte(prompt), 0o600); err != nil {
		return "", fmt.Errorf("writing the task for the agent to %s: %w. Pick another folder with --dir", path, err)
	}
	return path, nil
}

// openPRTimeout is the longest pushing and opening the pull request may
// take after the agent's run.
const openPRTimeout = 10 * time.Minute

// prRequest is what --open-pr opens a pull request with.
type prRequest struct {
	repo, startID string
	task, title   string // the task's reference (e.g. #12) and title, when known
	command       string // the person's command that opens it
}

// prBody is the pull request's description: it closes the task when the
// task is an issue number.
func (p prRequest) body() string {
	if regexp.MustCompile(`^#[0-9]+$`).MatchString(p.task) {
		return "Closes " + p.task + "\n\nOpened by mergepace work for start " + p.startID + "."
	}
	if p.task != "" {
		return "For " + p.task + ".\n\nOpened by mergepace work for start " + p.startID + "."
	}
	return "Opened by mergepace work for start " + p.startID + "."
}

func (p prRequest) prTitle() string {
	switch {
	case p.title != "":
		return p.title
	case p.task != "":
		return "Changes for " + p.task
	}
	return "Changes from start " + p.startID
}

// openPR is --open-pr, run after the agent exited 0 in dir (a clone): what
// the agent left uncommitted is committed on a new branch, the branch is
// pushed (with the run's git access from Mergepace when it has some, which
// can only push, else this computer's own sign-in), and, for a branch that
// wasn't on the git host before, the person's command opens the pull
// request with this computer's own sign-in. It says what it did on out.
func openPR(ctx context.Context, dir string, p prRequest, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, openPRTimeout)
	defer cancel()
	genv := gitEnvFrom(ctx) // the run's git access, when Mergepace gives it (#6510)
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = agentEnv(os.Environ(), genv) // no worker key reaches git; the run's own git access may (#6510)
		b, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(string(b)))
		}
		return strings.TrimSpace(string(b)), nil
	}
	fail := func(err error) error {
		return fmt.Errorf("--open-pr: %w. The start's folder is removed now, so its changes are lost; check this computer's git sign-in for %s", err, p.repo)
	}
	head, err := git("symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		return fmt.Errorf("--open-pr: the start's folder isn't a clone with an origin (%v), so nothing was pushed. Check --clone", err)
	}
	base := strings.TrimPrefix(head, "origin/")
	branch, _ := git("symbolic-ref", "--quiet", "--short", "HEAD") // "" when detached
	status, err := git("status", "--porcelain")
	if err != nil {
		return fail(err)
	}
	dirty := status != ""
	ahead := func() (bool, error) {
		n, err := git("rev-list", "--count", "refs/remotes/origin/HEAD..HEAD")
		return n != "0", err
	}
	changed, err := ahead()
	if err != nil {
		return fail(err)
	}
	if !dirty && !changed {
		fmt.Fprintf(out, "The agent changed nothing in %s, so no pull request was opened.\n", p.repo)
		return nil
	}
	if branch == "" || branch == base {
		// Never the default branch: a branch of this start's own.
		// Not mergepace/: those are setup changes, which always wait for
		// a person.
		branch = "builder/" + cleanName(p.startID)
		if _, err := git("checkout", "--quiet", "-b", branch); err != nil {
			return fail(err)
		}
	}
	if dirty {
		if _, err := git("add", "--all"); err != nil {
			return fail(err)
		}
		if _, err := git("commit", "--quiet", "--no-verify", "-m", p.prTitle()); err != nil {
			return fmt.Errorf("--open-pr: committing what the agent left failed (%v). Set this computer's git name and email: git config --global user.name \"<name>\" and user.email \"<email>\"", err)
		}
	}
	// A branch with an upstream already (e.g. a pull request's, for a fix)
	// is pushed there and has its pull request.
	upstream, uerr := git("rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
	remote, target := "origin", branch
	if uerr == nil {
		if r, b, ok := strings.Cut(upstream, "/"); ok {
			remote, target = r, b
		}
	}
	if target == base {
		return fmt.Errorf("--open-pr: the agent's branch %s pushes to the default branch %s, so nothing was pushed", branch, base)
	}
	// A branch the agent pushed itself may have its pull request already.
	existed, err := git("ls-remote", "--heads", "--", remote, "refs/heads/"+target)
	if err != nil {
		return fail(err)
	}
	if _, err := git("push", "--quiet", "--", remote, "HEAD:refs/heads/"+target); err != nil {
		return fail(err)
	}
	fmt.Fprintf(out, "Pushed branch %s to %s.\n", target, p.repo)
	if uerr == nil || existed != "" {
		fmt.Fprintf(out, "The branch was on the git host already, so its pull request is updated rather than opened.\n")
		return nil
	}
	argv := []string{"sh", "-c", p.command}
	if runtime.GOOS == "windows" {
		argv = []string{"cmd", "/C", p.command}
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	vars := map[string]string{
		"MERGEPACE_REPO": p.repo, "MERGEPACE_START_ID": p.startID, "MERGEPACE_TASK": p.task,
		"MERGEPACE_BRANCH": target, "MERGEPACE_BASE": base,
		"MERGEPACE_PR_TITLE": p.prTitle(), "MERGEPACE_PR_BODY": p.body(),
	}
	cmd.Env = agentEnv(os.Environ(), vars)
	cmd.Stdout, cmd.Stderr = out, os.Stderr
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("--open-pr: the branch %s was pushed, but the command that opens the pull request failed (%v). Open it from %s yourself, and check the command: %s", target, err, target, p.command)
	}
	return nil
}

// errOpenPRNeedsClone is the refusal of --open-pr without --clone.
var errOpenPRNeedsClone = errors.New(`--open-pr needs --clone, so the agent starts in a clone the worker can push from: add --clone "https://git.example.com/{repo}.git"`)

// openPRLine says, before the worker starts (and in --print), what
// --open-pr does in the person's name.
func openPRLine(command string) string {
	return "After each builder run that changed something, this worker commits it, pushes a branch with this computer's git sign-in and runs " + shellQuote(command) + " to open the pull request (--open-pr)."
}
