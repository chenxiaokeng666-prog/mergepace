package main

// mergepace usage codex (#295): read `codex exec --json` output on stdin
// and send its sums as one final usage report.

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	mpusage "github.com/mergepace/mergepace/internal/usage"
)

// usageIn is where the reporter reads (tests replace it).
var usageIn io.Reader = os.Stdin

func runUsageCmd(args []string) (int, error) {
	if len(args) == 0 || args[0] != "codex" {
		return 2, errors.New(`say which output to read: mergepace usage codex --repo owner/name [--start s-…] [--agent name] < events.jsonl`)
	}
	fs := flag.NewFlagSet("usage codex", flag.ContinueOnError)
	repoFlag := fs.String("repo", "", "the repository (default MERGEPACE_REPO)")
	start := fs.String("start", os.Getenv("MERGEPACE_START_ID"), "the run's start ID, when Mergepace started it")
	agentFlag := fs.String("agent", os.Getenv("MERGEPACE_AGENT"), "the agent's name")
	if err := fs.Parse(args[1:]); err != nil {
		return 2, err
	}
	if err := noExtraArgs(fs); err != nil {
		return 2, err
	}
	repo, err := repoName(*repoFlag)
	if err != nil {
		return 2, err
	}
	col := mpusage.NewCodexCollector()
	if _, err := io.Copy(col, bufio.NewReader(usageIn)); err != nil {
		return 1, fmt.Errorf("reading codex's output: %w", err)
	}
	got, ok := col.Report(true)
	if !ok {
		fmt.Fprintln(stdout, "No usage in this output (no turn completed), so nothing was sent.")
		return 0, nil
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	r := got
	r.Repo, r.ReportID, r.StartID, r.Agent, r.Kind = repo, "codex-"+hex.EncodeToString(b), *start, *agentFlag, "final"
	if r.End == "" {
		r.End = "done"
	}
	r.EndedAt = time.Now().UTC().Format(time.RFC3339)
	body, code, err := callAPI("/api/v1/usage", r)
	if err != nil {
		return 1, err
	}
	if code != http.StatusAccepted && code != http.StatusOK {
		return 1, serverError(body, code)
	}
	fmt.Fprintf(stdout, "Sent: %d tokens read, %d written, %d from cache over %d turns.\n", *r.Tokens.Read, *r.Tokens.Written, *r.Tokens.CacheRead, *r.Steps)
	return 0, nil
}
