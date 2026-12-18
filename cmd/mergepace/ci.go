package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mergepace/mergepace/internal/cigate"
	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
)

// runCI is the first step of a pipeline. It never fails the pipeline on its
// own trouble: when unsure, it says "run".
func runCI(args []string) int {
	fs := flag.NewFlagSet("ci", flag.ContinueOnError)
	cfgPath := fs.String("config", config.FileName, "settings file")
	repo := fs.String("repo", os.Getenv("GITHUB_REPOSITORY"), "repository as owner/name")
	branch := fs.String("branch", "", "branch being tested (default: from the CI environment)")
	sha := fs.String("sha", "", "commit being tested (default: from the CI environment)")
	settle := fs.Int("settle", 0, "seconds to wait before checking; without it, ci.settle_seconds in the settings file")
	strict := fs.Bool("strict", false, "exit 3 instead of 0 when the run should be skipped")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0 // --help printed the help: nothing to run
		}
		fmt.Fprintln(os.Stderr, "mergepace ci: running as usual:", err)
		return emit(true)
	}

	env := detect()
	if env.skipReason != "" {
		fmt.Println(env.skipReason)
		return emit(true)
	}
	cfg, _, err := loadConfig(fs, *cfgPath) // a missing --config file is reported, never fatal
	if err != nil {
		fmt.Fprintln(os.Stderr, "mergepace ci: can't read settings, running as usual:", err)
		return emit(true)
	}
	if *branch == "" {
		*branch = env.branch
	}
	if *sha == "" {
		*sha = env.sha
	}
	secs := cfg.CI.SettleSeconds
	fs.Visit(func(f *flag.Flag) { // --settle 0 means no wait, so check that it was given
		if f.Name == "settle" && *settle >= 0 {
			secs = *settle
		}
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	gh, err := github.FromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, "mergepace ci: running as usual:", err)
		return emit(true)
	}
	in := cigate.Input{Repo: *repo, Branch: *branch, SHA: *sha, Settle: time.Duration(secs) * time.Second}
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		// Find this workflow, so only its own runs count as covering this one.
		owner, name, _ := strings.Cut(*repo, "/")
		runID, _ := strconv.ParseInt(os.Getenv("GITHUB_RUN_ID"), 10, 64)
		if runID == 0 {
			fmt.Fprintln(os.Stderr, "mergepace ci: GITHUB_RUN_ID is missing, running as usual.")
			return emit(true)
		}
		wf, err := gh.WorkflowOfRun(ctx, owner, name, runID)
		if err != nil || wf == 0 {
			fmt.Fprintln(os.Stderr, "mergepace ci: can't tell which workflow this is, running as usual:", err)
			return emit(true)
		}
		in.WorkflowID = wf
	}
	d, err := cigate.Decide(ctx, ciSource{gh}, in)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mergepace ci: running as usual:", err)
		return emit(true)
	}
	fmt.Println(d.Reason)
	emit(d.Run)
	if !d.Run && *strict {
		return 3
	}
	return 0
}

// ciSource is the GitHub client as cigate.Source: a branch GitHub answers
// 404 for (deleted, or in a fork) comes back wrapping codehost.ErrNotFound,
// with GitHub's own error kept for the message.
type ciSource struct{ gh *github.Client }

func (s ciSource) BranchHead(ctx context.Context, owner, name, branch string) (string, error) {
	head, err := s.gh.BranchHead(ctx, owner, name, branch)
	var ge *github.Error
	if errors.As(err, &ge) && ge.Status == http.StatusNotFound {
		return head, fmt.Errorf("%w: %w", codehost.ErrNotFound, err)
	}
	return head, err
}

func (s ciSource) RunsForCommit(ctx context.Context, owner, name string, workflowID int64, sha string) (int, error) {
	return s.gh.RunsForCommit(ctx, owner, name, workflowID, sha)
}

// ciEnv is what the CI environment says about this run.
type ciEnv struct {
	branch, sha string
	// skipReason is set when this run should not be gated at all.
	skipReason string
}

// detect reads the branch and commit from the CI environment. For pull
// requests on GitHub Actions it uses the pull request's head, not the
// temporary merge commit. On GitHub Actions only push and pull_request runs
// are gated; re-runs, forks, schedules, manual and merge-queue runs always go
// ahead.
func detect() ciEnv {
	e := ciEnv{branch: os.Getenv("GITHUB_REF_NAME"), sha: os.Getenv("GITHUB_SHA")}
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		ev := os.Getenv("GITHUB_EVENT_NAME")
		switch {
		case ev != "push" && ev != "pull_request":
			e.skipReason = fmt.Sprintf("This is a %q run, which is never skipped.", ev)
			return e
		case os.Getenv("GITHUB_RUN_ATTEMPT") != "" && os.Getenv("GITHUB_RUN_ATTEMPT") != "1":
			e.skipReason = "This is a re-run, which is never skipped."
			return e
		case os.Getenv("GITHUB_REF_TYPE") == "tag":
			e.skipReason = "This is a tag push, which is never skipped."
			return e
		}
	}
	if os.Getenv("GITHUB_EVENT_NAME") == "pull_request" {
		var payload struct {
			PullRequest *struct {
				Head struct {
					Ref  string `json:"ref"`
					SHA  string `json:"sha"`
					Repo *struct {
						FullName string `json:"full_name"`
					} `json:"repo"`
				} `json:"head"`
			} `json:"pull_request"`
		}
		b, err := os.ReadFile(os.Getenv("GITHUB_EVENT_PATH"))
		if err != nil || json.Unmarshal(b, &payload) != nil || payload.PullRequest == nil {
			e.skipReason = "Couldn't read the pull request details, so running as usual."
			return e
		}
		h := payload.PullRequest.Head
		// A missing head repository means the fork was deleted.
		if h.Repo == nil || !strings.EqualFold(h.Repo.FullName, os.Getenv("GITHUB_REPOSITORY")) {
			e.skipReason = "This pull request comes from a fork, so it's never skipped."
			return e
		}
		e.branch, e.sha = h.Ref, h.SHA
	}
	// Other CI systems.
	if e.branch == "" {
		e.branch = firstEnv("CI_COMMIT_REF_NAME", "BUILDKITE_BRANCH", "CIRCLE_BRANCH")
	}
	if e.sha == "" {
		e.sha = firstEnv("CI_COMMIT_SHA", "BUILDKITE_COMMIT", "CIRCLE_SHA1")
	}
	return e
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// emit writes run=true|false for GitHub Actions and returns exit code 0.
func emit(run bool) int {
	if out := os.Getenv("GITHUB_OUTPUT"); out != "" {
		if err := appendLine(out, fmt.Sprintf("run=%t", run)); err != nil {
			fmt.Fprintln(os.Stderr, "mergepace ci: warning: couldn't write GITHUB_OUTPUT:", err)
		}
	}
	fmt.Printf("run=%t\n", run)
	return 0
}

func appendLine(path, line string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(f, line); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
