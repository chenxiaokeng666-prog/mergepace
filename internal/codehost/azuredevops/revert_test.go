package azuredevops

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
)

var _ codehost.Reverter = (*Adapter)(nil)

// Pull requests the revert fake knows (all completed unless noted).
const (
	rvDone      = 10 // the revert is done on the first answer
	rvSlow      = 11 // queued, then in progress, then completed
	rvActive    = 12 // not completed
	rvRefused   = 13 // the reverts call answers 403
	rvExists    = 14 // the branch exists (409)
	rvConflicts = 15 // the revert ends in conflicts
	rvNever     = 16 // never finishes
	rvAbandoned = 17 // abandoned
)

// revertFake is Azure DevOps's reverts and pull request calls for the
// tests; it records what was asked.
type revertFake struct {
	mu      sync.Mutex
	reverts []map[string]any // bodies of revert requests
	reads   int              // reads of a revert
	opened  []map[string]any // bodies of pull requests made
	pr      int              // the revert's pull request asked for
}

func (f *revertFake) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	write := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	refuse := func(status int, typeKey string) {
		write(status, map[string]any{"message": "TF401000: refused for " + token, "typeKey": typeKey})
	}
	root := "/acme/_apis/git/repositories/" + repoID
	p := r.URL.EscapedPath()
	var in map[string]any
	if r.Method == http.MethodPost {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &in)
	}
	switch {
	case strings.HasPrefix(p, root+"/pullRequests/") && r.Method == http.MethodGet:
		n, _ := strconv.Atoi(strings.TrimPrefix(p, root+"/pullRequests/"))
		if n == 999 {
			refuse(http.StatusNotFound, "GitPullRequestNotFoundException")
			return
		}
		pr := fakePR(n)
		switch n {
		case rvActive:
		case rvAbandoned:
			pr["status"], pr["closedDate"] = "abandoned", "2026-11-22T12:00:00Z"
		default:
			pr["status"], pr["closedDate"] = "completed", "2026-11-21T12:00:00Z"
		}
		write(http.StatusOK, pr)
	case p == root+"/reverts" && r.Method == http.MethodPost:
		f.reverts = append(f.reverts, in)
		src, _ := in["source"].(map[string]any)
		n, _ := src["pullRequestId"].(float64)
		f.pr = int(n)
		switch f.pr {
		case rvRefused:
			refuse(http.StatusForbidden, "UnauthorizedRequestException")
		case rvExists:
			refuse(http.StatusConflict, "GitRefAlreadyExistsException")
		case rvDone:
			write(http.StatusAccepted, map[string]any{"revertId": 7, "status": "completed"})
		case rvConflicts:
			write(http.StatusAccepted, map[string]any{"revertId": 7, "status": "conflicts"})
		default:
			write(http.StatusAccepted, map[string]any{"revertId": 7, "status": "queued"})
		}
	case p == root+"/reverts/7" && r.Method == http.MethodGet:
		f.reads++
		status := "inProgress"
		if f.pr == rvSlow && f.reads >= 2 {
			status = "completed"
		}
		write(http.StatusOK, map[string]any{"revertId": 7, "status": status})
	case p == root+"/pullRequests" && r.Method == http.MethodPost:
		f.opened = append(f.opened, in)
		write(http.StatusCreated, map[string]any{
			"pullRequestId": 99, "title": in["title"], "status": "active",
			"creationDate":  "2026-11-27T10:00:00Z",
			"sourceRefName": in["sourceRefName"], "targetRefName": in["targetRefName"],
			"createdBy":  map[string]any{"id": devID, "uniqueName": "dev@acme.example"},
			"repository": repoRef(),
		})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// revertAdapter is an adapter on the fake with a clock that waits for
// nothing; waits records what it was asked to wait.
func revertAdapter(t *testing.T) (*Adapter, *revertFake, *[]time.Duration) {
	t.Helper()
	f := &revertFake{}
	srv := httptest.NewTLSServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	a := newAdapter(t, srv)
	var waits []time.Duration
	a.sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	return a, f, &waits
}

func TestRevertChangeOpensThePullRequest(t *testing.T) {
	t.Parallel()
	a, f, waits := revertAdapter(t)
	c, err := a.RevertChange(context.Background(), strings.ToUpper(repoID), rvDone, "Undo !10", "Undoes the merge.")
	if err != nil {
		t.Fatalf("RevertChange = %v", err)
	}
	if c.Number != 99 || c.State != codehost.ChangeOpen || c.Head != "revert-10" || c.Base != "main" || c.Title != "Undo !10" {
		t.Errorf("change = %+v", c)
	}
	if len(f.reverts) != 1 || f.reads != 0 || len(*waits) != 0 {
		t.Errorf("%d reverts, %d reads, waits %v; want 1, 0, none", len(f.reverts), f.reads, *waits)
	}
	rv := f.reverts[0]
	if rv["generatedRefName"] != "refs/heads/revert-10" || rv["ontoRefName"] != "refs/heads/main" {
		t.Errorf("revert asked = %v", rv)
	}
	if len(f.opened) != 1 || f.opened[0]["sourceRefName"] != "refs/heads/revert-10" ||
		f.opened[0]["targetRefName"] != "refs/heads/main" || f.opened[0]["description"] != "Undoes the merge." {
		t.Errorf("pull request made = %v", f.opened)
	}
}

func TestRevertChangeWaitsForTheRevert(t *testing.T) {
	t.Parallel()
	a, f, waits := revertAdapter(t)
	c, err := a.RevertChange(context.Background(), repoID, rvSlow, "t", "b")
	if err != nil || c.Number != 99 {
		t.Fatalf("RevertChange = %+v, %v", c, err)
	}
	if f.reads != 2 || len(*waits) != 1 || (*waits)[0] != revertWait {
		t.Errorf("%d reads, waits %v; want 2 reads and one wait", f.reads, *waits)
	}
	if len(f.reverts) != 1 || len(f.opened) != 1 {
		t.Errorf("%d reverts, %d pull requests; want 1 and 1", len(f.reverts), len(f.opened))
	}
}

func TestRevertChangeRefusals(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		repo    string
		number  int
		want    error
		reverts int
	}{
		{"not completed", repoID, rvActive, errNotMerged, 0},
		{"abandoned", repoID, rvAbandoned, errNotMerged, 0},
		{"refused", repoID, rvRefused, errRevertNoGo, 1},
		{"branch exists", repoID, rvExists, errRevertExist, 1},
		{"conflicts", repoID, rvConflicts, errRevertFail, 1},
		{"never finishes", repoID, rvNever, errRevertSlow, 1},
		{"no such pull request", repoID, 999, codehost.ErrNotFound, 0},
		{"not a number", repoID, 0, codehost.ErrNotFound, 0},
		{"not a repository ID", "../" + repoID, rvDone, codehost.ErrNotFound, 0},
	} {
		a, f, waits := revertAdapter(t)
		_, err := a.RevertChange(context.Background(), c.repo, c.number, "t", "b")
		if !errors.Is(err, c.want) {
			t.Errorf("%s: RevertChange = %v; want %v", c.name, err, c.want)
		} else if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "TF401000") {
			t.Errorf("%s: error %q holds the answer's text", c.name, err)
		}
		if len(f.reverts) != c.reverts {
			t.Errorf("%s: %d reverts asked; want %d", c.name, len(f.reverts), c.reverts)
		}
		if len(f.opened) != 0 {
			t.Errorf("%s: a pull request was made after a refusal", c.name)
		}
		if c.want == errRevertSlow && (f.reads != revertReads || len(*waits) != revertReads-1) {
			t.Errorf("%s: %d reads, %d waits; want %d and %d", c.name, f.reads, len(*waits), revertReads, revertReads-1)
		}
	}
	for _, e := range []error{errNotMerged, errRevertNoGo, errRevertExist, errRevertFail, errRevertSlow} {
		if !strings.Contains(e.Error(), ": ") && !strings.Contains(e.Error(), ". ") {
			t.Errorf("%q doesn't say what to do", e)
		}
	}
}
