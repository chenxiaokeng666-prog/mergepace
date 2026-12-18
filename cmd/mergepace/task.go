package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

// mergepace task add|edit|remove (#250; tasks design, "The built-in list"):
// add, change and remove tasks of Mergepace's own list through
// /api/v1/tasks, with the same server address and access key as
// mergepace next (MERGEPACE_URL, MERGEPACE_TOKEN). Only an access key made
// for the repository may: the server refuses the server-wide one.

const taskUsage = `Usage:
  mergepace task add --title "Fix the login page" [--ref LIN-482] [--url URL] [--paths a,b] [--done-when text] [--priority 0-3] [--repo owner/name]
  mergepace task edit --ref REF [--title …] [--url …] [--paths …] [--done-when …] [--priority …] [--repo owner/name]
  mergepace task remove --ref REF [--repo owner/name]
add sends the task again with the same --ref to update it (a done task is left as it is).
edit changes only the flags you give; an empty value clears it (--url "").
Exit codes: 0 done, 1 Mergepace refused or couldn't be reached (the message says why), 2 a mistake in the command.`

// runTask runs mergepace task with its subcommand.
func runTask(args []string) (int, error) {
	if len(args) == 0 {
		return 2, errors.New("say what to do with the task: add, edit or remove.\n" + taskUsage)
	}
	op := args[0]
	switch op {
	case "add", "edit", "remove":
	case "help", "-h", "--help":
		fmt.Fprintln(stdout, taskUsage)
		return 0, nil
	default:
		return 2, fmt.Errorf("unknown task command %q: use add, edit or remove.\n%s", plain(op), taskUsage)
	}
	fs := flag.NewFlagSet("task "+op, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repo := fs.String("repo", os.Getenv("MERGEPACE_REPO"), "repository as owner/name")
	ref := fs.String("ref", "", "the task's ref: your own ID (e.g. LIN-482), or the one Mergepace gave back")
	agent := fs.String("agent", "", "who makes the change, for the activity log (default: MERGEPACE_AGENT)")
	asJSON := fs.Bool("json", false, "print the server's JSON answer")
	var title, link, paths, doneWhen *string
	var priority *int
	if op != "remove" {
		title = fs.String("title", "", "a few words saying what the task is")
		link = fs.String("url", "", "a link to the task's text, http:// or https://")
		paths = fs.String("paths", "", "comma-separated files or globs the task may change, e.g. web/**,api/users.go")
		doneWhen = fs.String("done-when", "", "what must be true for the task to be done")
		priority = fs.Int("priority", 0, "0 to 3, higher goes first (3 is urgent)")
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stdout, taskUsage)
			return 0, nil
		}
		return 2, fmt.Errorf("%v.\n%s", err, taskUsage)
	}
	if err := noExtraArgs(fs); err != nil {
		return 2, err
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	r, err := repoName(*repo)
	if err != nil {
		return 2, err
	}
	body := map[string]any{"repo": r}
	if v := strings.TrimSpace(*ref); v != "" {
		body["ref"] = v
	}
	if name, err := agentName(*agent); err == nil {
		body["agent"] = name // optional: it names who made the change
	}
	method := http.MethodPost
	switch op {
	case "add":
		if strings.TrimSpace(*title) == "" {
			return 2, errors.New(`add needs --title: a few words saying what the task is, for example: mergepace task add --title "Fix the login page"`)
		}
	case "edit":
		method = http.MethodPatch
		if body["ref"] == nil {
			return 2, errors.New("edit needs --ref: the task to change, for example: mergepace task edit --ref LIN-482 --priority 2")
		}
		if !set["title"] && !set["url"] && !set["paths"] && !set["done-when"] && !set["priority"] {
			return 2, errors.New("edit needs at least one change: --title, --url, --paths, --done-when or --priority")
		}
	case "remove":
		method = http.MethodDelete
		if body["ref"] == nil {
			return 2, errors.New("remove needs --ref: the task to remove, for example: mergepace task remove --ref LIN-482")
		}
	}
	if op != "remove" {
		// add sends every field (the task as sent replaces the one kept);
		// edit sends only the flags given.
		if op == "add" || set["title"] {
			body["title"] = *title
		}
		if op == "add" || set["url"] {
			body["url"] = *link
		}
		if op == "add" || set["paths"] {
			body["paths"] = splitList(*paths)
		}
		if op == "add" || set["done-when"] {
			body["done_when"] = *doneWhen
		}
		if op == "add" || set["priority"] {
			body["priority"] = *priority
		}
	}
	b, code, err := doAPI(method, "/api/v1/tasks", nil, body)
	if err != nil {
		return 1, err
	}
	if code != http.StatusOK && code != http.StatusCreated {
		return 1, serverError(b, code)
	}
	var ans struct {
		Status string `json:"status"`
		Ref    string `json:"ref"`
		Title  string `json:"title"`
		Note   string `json:"note"`
	}
	if err := json.Unmarshal(b, &ans); err != nil {
		return 1, fmt.Errorf("unexpected answer from the server: %w", err)
	}
	if *asJSON {
		writeJSONLine(b)
		return 0, nil
	}
	ref2 := plain(ans.Ref)
	switch ans.Status {
	case "added":
		fmt.Fprintf(stdout, "Added task %s: %s\n", ref2, plain(ans.Title))
	case "updated":
		fmt.Fprintf(stdout, "Updated task %s: %s\n", ref2, plain(ans.Title))
	case "removed":
		fmt.Fprintf(stdout, "Removed task %s.\n", ref2)
	case "ignored":
		fmt.Fprintf(stdout, "Nothing changed: task %s is done.\n", ref2)
	default:
		return 1, fmt.Errorf("unknown status %q from the server", plain(ans.Status))
	}
	if ans.Note != "" && ans.Status != "ignored" {
		fmt.Fprintln(stdout, plain(ans.Note))
	}
	return 0, nil
}

// splitList is a comma-separated list, each item trimmed, empty ones
// dropped; never nil, so an empty one clears the list.
func splitList(s string) []string {
	list := []string{}
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			list = append(list, p)
		}
	}
	return list
}
