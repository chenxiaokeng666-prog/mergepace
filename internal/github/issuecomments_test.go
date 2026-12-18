package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// IssueComments reads every page and lists the comments oldest first, even
// when a page comes back out of order.
func TestIssueCommentsOldestFirst(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	comment := func(i int) string {
		at := base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		return fmt.Sprintf(`{"body":"c%d","user":{"login":"rev","id":3},"author_association":"MEMBER","created_at":%q,"updated_at":%q}`, i, at, at)
	}
	var pages atomic.Int32
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/app/issues/7/comments" {
			http.NotFound(w, r)
			return
		}
		pages.Add(1)
		var list []string
		switch r.URL.Query().Get("page") {
		case "1":
			for i := 99; i >= 0; i-- { // a full page, newest first
				list = append(list, comment(i+1))
			}
		case "2":
			list = []string{comment(0)} // older than every comment on page 1
		}
		fmt.Fprint(w, "["+strings.Join(list, ",")+"]")
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.IssueComments(context.Background(), "acme", "app", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 101 || pages.Load() != 2 {
		t.Fatalf("%d comments over %d pages, want 101 over 2", len(got), pages.Load())
	}
	for i, cm := range got {
		if cm.Body != fmt.Sprintf("c%d", i) {
			t.Fatalf("comment %d is %q, want c%d: not oldest first", i, cm.Body, i)
		}
	}
	if got[0].User.Login != "rev" || got[0].User.ID != 3 || got[0].AuthorAssociation != "MEMBER" {
		t.Fatalf("author: %+v", got[0])
	}
}

// With every page full the newest may be missing: no list, and an error
// that says so. A failed read fails too.
func TestIssueCommentsTooManyOrFailed(t *testing.T) {
	t.Parallel()
	full := "[" + strings.TrimSuffix(strings.Repeat(`{"body":"x","created_at":"2026-11-01T10:00:00Z"},`, 100), ",") + "]"
	var pages atomic.Int32
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/issues/8/comments") {
			http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
			return
		}
		pages.Add(1)
		fmt.Fprint(w, full)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.IssueComments(context.Background(), "acme", "app", 7)
	if !errors.Is(err, ErrTooManyComments) || got != nil {
		t.Fatalf("every page full: %d comments, %v; want none and ErrTooManyComments", len(got), err)
	}
	if n := pages.Load(); n != maxIssueCommentPages {
		t.Fatalf("read %d pages, want %d", n, maxIssueCommentPages)
	}
	if got, err := c.IssueComments(context.Background(), "acme", "app", 8); err == nil || got != nil {
		t.Fatalf("failed read: %d comments, %v; want an error", len(got), err)
	}
}

// LastLabelled gives the newest time the label was added and who added it,
// across pages and ignoring case; none when no event adds it or the last
// adder has no account; with every page full, ErrTooManyEvents, and a
// failed read fails.
func TestLastLabelled(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	ev := func(event, login, label string, min int) string {
		actor := "null"
		if login != "" {
			actor = fmt.Sprintf(`{"login":%q}`, login)
		}
		return fmt.Sprintf(`{"event":%q,"actor":%s,"label":{"name":%q},"created_at":%q}`, event, actor, label, base.Add(time.Duration(min)*time.Minute).Format(time.RFC3339))
	}
	pages := map[int][][]string{
		// The newest add is on page 2, after a full page.
		1: {append([]string{ev("labeled", "old", "plan", 0)}, strings.Split(strings.TrimSuffix(strings.Repeat(ev("commented", "x", "", 1)+"\x00", 99), "\x00"), "\x00")...),
			{ev("unlabeled", "lead", "plan", 2), ev("labeled", "lead", " PLAN ", 3), ev("labeled", "other", "bug", 4)}},
		2: {{ev("labeled", "lead", "bug", 1)}},
		3: {{ev("labeled", "lead", "plan", 1), ev("labeled", "", "plan", 2)}},
	}
	full := "[" + strings.TrimSuffix(strings.Repeat(ev("labeled", "x", "plan", 1)+",", 100), ",") + "]"
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var n int
		if _, err := fmt.Sscanf(r.URL.Path, "/repos/acme/app/issues/%d/events", &n); err != nil {
			http.NotFound(w, r)
			return
		}
		switch n {
		case 4:
			fmt.Fprint(w, full)
			return
		case 5:
			http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
			return
		}
		var page int
		fmt.Sscanf(r.URL.Query().Get("page"), "%d", &page)
		if page < 1 || page > len(pages[n]) {
			fmt.Fprint(w, "[]")
			return
		}
		fmt.Fprint(w, "["+strings.Join(pages[n][page-1], ",")+"]")
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	ctx := context.Background()
	got, found, err := c.LastLabelled(ctx, "acme", "app", 1, "plan")
	if err != nil || !found || got.Login != "lead" || !got.At.Equal(base.Add(3*time.Minute)) {
		t.Fatalf("issue 1: %+v, %v, %v; want lead at +3m", got, found, err)
	}
	if got, found, err := c.LastLabelled(ctx, "acme", "app", 2, "plan"); err != nil || found {
		t.Errorf("never added: %+v, %v, %v", got, found, err)
	}
	if got, found, err := c.LastLabelled(ctx, "acme", "app", 3, "plan"); err != nil || found {
		t.Errorf("last added by no account: %+v, %v, %v; want not found", got, found, err)
	}
	if _, found, err := c.LastLabelled(ctx, "acme", "app", 4, "plan"); !errors.Is(err, ErrTooManyEvents) || found {
		t.Errorf("every page full: %v, %v", found, err)
	}
	if _, found, err := c.LastLabelled(ctx, "acme", "app", 5, "plan"); err == nil || found {
		t.Errorf("failed read: %v, %v", found, err)
	}
}

// MergedLinkedPulls lists, oldest first, when the pull requests that close an
// issue were merged; references from issues, pull requests not merged, and
// merged ones that only mention the issue (no closing commit at that time)
// aren't listed.
func TestMergedLinkedPulls(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/issues/7/timeline" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `[
		 {"event":"labeled"},
		 {"event":"closed","commit_id":"abc","created_at":"2026-11-02T10:00:01Z"},
		 {"event":"closed","created_at":"2026-11-01T10:00:00Z"},
		 {"event":"cross-referenced","source":{"issue":{"pull_request":{"merged_at":"2026-11-02T10:00:00Z"}}}},
		 {"event":"cross-referenced","source":{"issue":{"pull_request":{"merged_at":"2026-11-03T09:00:00Z"}}}},
		 {"event":"cross-referenced","source":{"issue":{"pull_request":{"merged_at":null}}}},
		 {"event":"cross-referenced","source":{"issue":{}}},
		 {"event":"cross-referenced","source":{"issue":{"pull_request":{"merged_at":"2026-11-01T10:00:00Z"}}}},
		 {"event":"closed","commit_id":"def","created_at":"2026-11-01T10:00:02Z"}]`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.MergedLinkedPulls(context.Background(), "o", "r", 7)
	if err != nil {
		t.Fatal(err)
	}
	// 3 Nov only mentions the issue (nothing closed it then); the manual
	// close on 1 Nov has no commit but 1 Nov's other close does.
	want := []time.Time{time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC), time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// RemoveIssueLabel deletes the label from the issue; one the issue doesn't
// have is not an error, any other refusal is.
func TestRemoveIssueLabel(t *testing.T) {
	t.Parallel()
	var paths []string
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.EscapedPath())
		switch {
		case strings.HasSuffix(r.URL.Path, "/gone"):
			http.Error(w, `{"message":"Label does not exist"}`, http.StatusNotFound)
		case strings.HasSuffix(r.URL.Path, "/denied"):
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		default:
			fmt.Fprint(w, `[]`)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	ctx := context.Background()
	if err := c.RemoveIssueLabel(ctx, "o", "r", 7, "needs answer"); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveIssueLabel(ctx, "o", "r", 7, "gone"); err != nil {
		t.Errorf("label not on the issue: %v", err)
	}
	var ge *Error
	if err := c.RemoveIssueLabel(ctx, "o", "r", 7, "denied"); !errors.As(err, &ge) || ge.Status != 404 {
		t.Errorf("refused: %v", err)
	}
	if paths[0] != "DELETE /repos/o/r/issues/7/labels/needs%20answer" {
		t.Errorf("path %q", paths[0])
	}
}
