package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

var _ codehost.Reverter = (*Adapter)(nil) // the adapter can undo a merge

const mergeCommit = "5555555555555555555555555555555555555555"

// revertFake answers the calls RevertChange makes on project 101 and
// records them. refuse is the status the commit revert answers with (0 =
// success); branchTaken makes the branch call answer 400.
func revertFake(t *testing.T, refuse int, branchTaken bool) (*httpTest, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var calls []string
	srv, _ := fakeGitLabWith(t, func(w http.ResponseWriter, r *http.Request, p string) bool {
		if !strings.HasPrefix(p, "/projects/101/") {
			return false
		}
		mu.Lock()
		calls = append(calls, r.Method+" "+p)
		mu.Unlock()
		write := func(status int, v any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(v)
		}
		switch {
		case r.Method == http.MethodGet && p == "/projects/101/merge_requests/20":
			write(200, mr(20, "merged", headSHA, map[string]any{"merge_commit_sha": mergeCommit}))
		case r.Method == http.MethodGet && p == "/projects/101/merge_requests/21":
			write(200, mr(21, "merged", headSHA, map[string]any{"squash_commit_sha": mergeCommit}))
		case r.Method == http.MethodGet && p == "/projects/101/merge_requests/22":
			write(200, mr(22, "opened", headSHA, nil))
		case r.Method == http.MethodGet && p == "/projects/101/merge_requests/23":
			write(200, mr(23, "merged", headSHA, nil)) // fast-forward: no commit
		case r.Method == http.MethodPost && p == "/projects/101/repository/branches":
			if r.URL.Query().Get("ref") != "main" || !strings.HasPrefix(r.URL.Query().Get("branch"), "revert-") {
				t.Errorf("branch made as %q; want revert-<n> from main", r.URL.RawQuery)
			}
			if branchTaken {
				write(400, map[string]any{"message": "Branch already exists " + token})
				return true
			}
			write(201, map[string]any{"name": "revert-20"})
		case r.Method == http.MethodPost && p == "/projects/101/repository/commits/"+mergeCommit+"/revert":
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			if !strings.HasPrefix(b["branch"], "revert-") {
				t.Errorf("revert body = %v; want the revert branch", b)
			}
			if refuse != 0 {
				write(refuse, map[string]any{"message": "refused " + token})
				return true
			}
			write(201, map[string]any{"id": "abc"})
		case r.Method == http.MethodDelete && strings.HasPrefix(p, "/projects/101/repository/branches/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && p == "/projects/101/merge_requests":
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			if b["target_branch"] != "main" || b["source_branch"] != "revert-20" && b["source_branch"] != "revert-21" || b["title"] != "Undo it" || b["description"] != "why" {
				t.Errorf("merge request body = %v", b)
			}
			write(201, mr(60, "opened", headSHA, map[string]any{"source_branch": b["source_branch"], "title": b["title"]}))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
		return true
	})
	return &httpTest{a: newAdapter(t, srv)}, &calls
}

// httpTest holds the adapter under test.
type httpTest struct{ a *Adapter }

func TestRevertChangeOpensTheRevertMergeRequest(t *testing.T) {
	t.Parallel()
	for _, n := range []int{20, 21} { // a merge commit, a squash commit
		h, calls := revertFake(t, 0, false)
		c, err := h.a.RevertChange(context.Background(), "101", n, "Undo it", "why")
		if err != nil {
			t.Fatalf("RevertChange(!%d) = %v", n, err)
		}
		if c.Number != 60 || c.Ref != "!60" || c.Base != "main" || c.State != codehost.ChangeOpen {
			t.Errorf("RevertChange(!%d) = %+v; want the new open merge request !60", n, c)
		}
		if len(*calls) != 4 {
			t.Errorf("RevertChange(!%d) made %v; want read, branch, revert, open", n, *calls)
		}
	}
}

func TestRevertChangeNotMergedIsAnError(t *testing.T) {
	t.Parallel()
	for _, n := range []int{22, 23} {
		h, calls := revertFake(t, 0, false)
		_, err := h.a.RevertChange(context.Background(), "101", n, "Undo it", "why")
		if err == nil || !strings.Contains(err.Error(), "!"+itoa(n)) || errors.Is(err, codehost.ErrUnsupported) {
			t.Errorf("RevertChange(!%d) = %v; want a plain error naming it", n, err)
		}
		if len(*calls) != 1 {
			t.Errorf("RevertChange(!%d) made %v; want only the read", n, *calls)
		}
	}
}

func TestRevertChangeRefusedMakesNothingAfter(t *testing.T) {
	t.Parallel()
	for _, status := range []int{400, 403, 409} {
		h, calls := revertFake(t, status, false)
		_, err := h.a.RevertChange(context.Background(), "101", 20, "Undo it", "why")
		if err == nil || strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "refused") {
			t.Errorf("revert answered %d: error = %v; want plain words without GitLab's text", status, err)
		}
		for _, c := range *calls {
			if c == "POST /projects/101/merge_requests" {
				t.Errorf("revert answered %d but a merge request was opened: %v", status, *calls)
			}
		}
	}
}

func TestRevertChangeBranchTakenSaysWhatToDo(t *testing.T) {
	t.Parallel()
	h, calls := revertFake(t, 0, true)
	_, err := h.a.RevertChange(context.Background(), "101", 20, "Undo it", "why")
	if err == nil || !strings.Contains(err.Error(), "revert-20") || strings.Contains(err.Error(), token) {
		t.Fatalf("RevertChange with the branch taken = %v; want it to name revert-20", err)
	}
	if len(*calls) != 2 {
		t.Errorf("made %v; want the read and the branch call only", *calls)
	}
}

func TestRevertChangeSendsNothingItCantName(t *testing.T) {
	t.Parallel()
	h, calls := revertFake(t, 0, false)
	for _, id := range []string{"", "abc", "101/../102"} {
		if _, err := h.a.RevertChange(context.Background(), id, 20, "t", "b"); !errors.Is(err, codehost.ErrNotFound) {
			t.Errorf("RevertChange in %q = %v; want ErrNotFound", id, err)
		}
	}
	if _, err := h.a.RevertChange(context.Background(), "101", 0, "t", "b"); !errors.Is(err, codehost.ErrNotFound) {
		t.Errorf("RevertChange of 0 = %v; want ErrNotFound", err)
	}
	if len(*calls) != 0 {
		t.Errorf("made calls %v", *calls)
	}
}
