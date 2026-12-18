// Package githubtest's Sample is a fake GitHub with sample repositories: the
// installation, its repositories, and for each one tasks (one waiting on a
// closed prerequisite), open pull requests with finished CI runs, and the
// checks and statuses of their heads. A test that counts calls wraps it
// (see cmd/mergepace's restart cost test) instead of writing the routes
// again.
package githubtest

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Sample is the fake: Repos are the full names it lists, Tasks and Pulls how
// many open tasks (issues labelled agent-ready) and pull requests each has,
// and Now the clock its installation token expires on.
type Sample struct {
	Repos        []string
	Tasks, Pulls int
	Now          func() time.Time
}

// ServeHTTP answers the paths the fake host knows, and 404 for the rest.
func (s *Sample) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	w.Header().Set("Content-Type", "application/json")
	switch {
	case p == "/app/installations":
		io.WriteString(w, `[{"id":1,"account":{"login":"acme"}}]`)
	case p == "/app/installations/1/access_tokens":
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"token":"tok","expires_at":%q}`, s.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	case p == "/app/hook/deliveries":
		io.WriteString(w, `[]`)
	case p == "/installation/repositories":
		var items []string
		for _, r := range s.Repos {
			items = append(items, fmt.Sprintf(`{"full_name":%q}`, r))
		}
		fmt.Fprintf(w, `{"repositories":[%s]}`, strings.Join(items, ","))
	case strings.HasPrefix(p, "/repos/"):
		s.repo(w, r, strings.Split(strings.TrimPrefix(p, "/repos/"), "/"))
	default:
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	}
}

func (s *Sample) repo(w http.ResponseWriter, r *http.Request, parts []string) {
	full := parts[0] + "/" + parts[1]
	rest := strings.Join(parts[2:], "/")
	pageOne := r.URL.Query().Get("page") == "" || r.URL.Query().Get("page") == "1"
	switch {
	case rest == "installation":
		io.WriteString(w, `{"id":1,"account":{"login":"acme"}}`)
	case rest == "":
		fmt.Fprintf(w, `{"id":%d,"full_name":%q,"default_branch":"main","private":false}`, 100+len(full), full)
	case rest == "issues" && pageOne:
		var items []string
		for n := 1; n <= s.Tasks; n++ {
			body := ""
			if n == 2 {
				body = `After: #900`
			}
			items = append(items, fmt.Sprintf(`{"number":%d,"title":"Task %d","body":%q,"state":"open","labels":[{"name":"agent-ready"}]}`, n, n, body))
		}
		io.WriteString(w, "["+strings.Join(items, ",")+"]")
	case rest == "issues/900":
		io.WriteString(w, `{"number":900,"state":"closed","closed_at":"2026-11-01T00:00:00Z"}`)
	case rest == "pulls" && pageOne:
		var items []string
		for n := 1; n <= s.Pulls; n++ {
			num := 100 + n
			items = append(items, fmt.Sprintf(`{"number":%d,"title":"Pull %d","user":{"login":"bot"},"state":"open","head":{"ref":"claude/x%d","sha":"s%d","repo":{"full_name":%q}},"base":{"ref":"main","repo":{"full_name":%q}}}`, num, n, n, n, full, full))
		}
		io.WriteString(w, "["+strings.Join(items, ",")+"]")
	case (strings.HasPrefix(rest, "pulls/") && strings.HasSuffix(rest, "/reviews")) ||
		(strings.HasPrefix(rest, "issues/") && strings.HasSuffix(rest, "/comments")):
		io.WriteString(w, `[]`)
	case rest == "rules/branches/main":
		io.WriteString(w, `[]`)
	case rest == "branches/main":
		io.WriteString(w, `{"name":"main","commit":{"sha":"m1"},"protected":false}`)
	case strings.HasPrefix(rest, "commits/") && strings.HasSuffix(rest, "/pulls"):
		io.WriteString(w, `[]`)
	case strings.HasPrefix(rest, "pulls/") && strings.HasSuffix(rest, "/commits"):
		var n int
		fmt.Sscanf(strings.TrimPrefix(rest, "pulls/"), "%d", &n)
		fmt.Fprintf(w, `[{"sha":"s%d","author":{"login":"bot","id":7},"committer":{"login":"bot","id":7},"commit":{"author":{"name":"bot","email":"bot@example.test"},"committer":{"name":"bot","email":"bot@example.test"}}}]`, n-100)
	case strings.HasPrefix(rest, "commits/") && !strings.Contains(strings.TrimPrefix(rest, "commits/"), "/"):
		io.WriteString(w, `{"sha":"`+strings.TrimPrefix(rest, "commits/")+`","author":{"login":"bot","id":7},"committer":{"login":"bot","id":7},"commit":{"author":{"name":"bot","email":"bot@example.test"},"committer":{"name":"bot","email":"bot@example.test"}}}`)
	case strings.HasPrefix(rest, "pulls/") && !strings.Contains(strings.TrimPrefix(rest, "pulls/"), "/"):
		s.pull(w, full, strings.TrimPrefix(rest, "pulls/"))
	case strings.HasPrefix(rest, "pulls/") && strings.HasSuffix(rest, "/files"):
		io.WriteString(w, `[{"filename":"internal/x/x.go"}]`)
	case rest == "actions/runs":
		var items []string
		for n := 1; n <= 3; n++ {
			items = append(items, fmt.Sprintf(`{"id":%d,"name":"ci","status":"completed","conclusion":"success","head_branch":"main","head_sha":"m%d","run_attempt":1,"created_at":"2026-11-22T10:00:00Z"}`, n, n))
		}
		fmt.Fprintf(w, `{"total_count":3,"workflow_runs":[%s]}`, strings.Join(items, ","))
	case strings.HasPrefix(rest, "issues/") && strings.HasSuffix(rest, "/events"):
		io.WriteString(w, `[{"event":"labeled","actor":{"login":"alex"},"label":{"name":"agent-ready"}}]`)
	case strings.HasPrefix(rest, "actions/runs/") && strings.HasSuffix(rest, "/jobs"):
		io.WriteString(w, `{"total_count":1,"jobs":[{"id":1,"name":"test","status":"completed","conclusion":"success"}]}`)
	case strings.HasPrefix(rest, "commits/") && strings.HasSuffix(rest, "/check-runs"):
		io.WriteString(w, `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"success","completed_at":"2026-11-22T10:00:00Z","app":{"id":5,"slug":"actions","name":"GitHub Actions"}}]}`)
	case strings.HasPrefix(rest, "commits/") && strings.HasSuffix(rest, "/status"):
		io.WriteString(w, `{"state":"success","total_count":0,"statuses":[]}`)
	case rest == "pulls" || rest == "issues":
		io.WriteString(w, `[]`)
	default:
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	}
}

// pull answers one pull request, as the list does for the same number (the
// n-th has head s<n> on branch claude/x<n>), with what a single read adds.
func (s *Sample) pull(w http.ResponseWriter, full, number string) {
	var num int
	if _, err := fmt.Sscanf(number, "%d", &num); err != nil || num <= 100 || num > 100+s.Pulls {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		return
	}
	n := num - 100
	fmt.Fprintf(w, `{"number":%d,"title":"Pull %d","user":{"login":"bot"},"state":"open","mergeable":true,"mergeable_state":"clean","additions":3,"deletions":1,"changed_files":1,"head":{"ref":"claude/x%d","sha":"s%d","repo":{"full_name":%q}},"base":{"ref":"main","repo":{"full_name":%q}}}`, num, n, n, n, full, full)
}
