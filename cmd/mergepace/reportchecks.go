package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
)

// checkFlags collects the repeatable --check flag of report-checks:
// "name=result" or "name=result: summary", result passed, failed or skipped.
type checkFlags []map[string]string

func (c *checkFlags) Set(v string) error {
	name, rest, ok := strings.Cut(v, "=")
	name = strings.TrimSpace(name)
	if !ok || name == "" {
		return fmt.Errorf("%q: write a check as name=result, for example --check \"go test=passed\"", v)
	}
	result, summary, _ := strings.Cut(rest, ":")
	result = strings.ToLower(strings.TrimSpace(result))
	switch result {
	case "passed", "failed", "skipped":
	default:
		return fmt.Errorf("%q: the result is passed, failed or skipped (skipped for a check you couldn't run here)", v)
	}
	ch := map[string]string{"name": name, "result": result}
	if s := strings.TrimSpace(summary); s != "" {
		ch["summary"] = s
	}
	*c = append(*c, ch)
	return nil
}

// runReportChecks reports the checks an agent ran on a pull request's head
// commit, as the report_checks tool does (POST /api/v1/checks). Builders
// without the MCP tools had no command for it and called the API by hand
// (2026-12-15).
func runReportChecks(args []string) (int, error) {
	fs := flag.NewFlagSet("report-checks", flag.ExitOnError)
	repo := fs.String("repo", os.Getenv("MERGEPACE_REPO"), "repository as owner/name")
	pr := fs.Int("pr", 0, "the pull request number")
	head := fs.String("head", "", "the commit the checks ran on (default: this folder's HEAD)")
	agent := fs.String("agent", "", "this agent's name (default: MERGEPACE_AGENT)")
	var checks checkFlags
	fs.Func("check", `a check you ran, as name=result or "name=result: summary" (repeat it)`, checks.Set)
	_ = fs.Parse(args)
	if err := noExtraArgs(fs); err != nil {
		return 2, err
	}
	if *pr <= 0 {
		return 2, errors.New(`--pr is required: it is the pull request's number, for example: mergepace report-checks --pr 42 --check "go test=passed"`)
	}
	if len(checks) == 0 {
		return 2, errors.New(`give at least one --check, for example --check "go test=passed" --check "e2e=skipped: no browser here"`)
	}
	r, err := repoName(*repo)
	if err != nil {
		return 2, err
	}
	name, err := agentName(*agent)
	if err != nil {
		return 2, err
	}
	sha := strings.TrimSpace(*head)
	if sha == "" {
		out, err := exec.Command("git", "rev-parse", "HEAD").Output()
		if err != nil {
			return 2, errors.New("--head is required outside a git folder: it is the commit the checks ran on")
		}
		sha = strings.TrimSpace(string(out))
	}
	b, code, err := callAPI("/api/v1/checks", map[string]any{"repo": r, "pr": *pr, "head": sha, "agent": name, "checks": []map[string]string(checks)})
	if err != nil {
		return 1, err
	}
	if code != http.StatusOK {
		return 1, serverErrorFor(r, b, code)
	}
	var ans struct {
		Why string `json:"why"`
	}
	if json.Unmarshal(b, &ans) == nil && ans.Why != "" {
		fmt.Fprintln(stdout, ans.Why)
	} else {
		fmt.Fprintf(stdout, "Reported %d checks on %s.\n", len(checks), sha)
	}
	return 0, nil
}
