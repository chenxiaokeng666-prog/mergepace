package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// PullComments reads every page and lists the comments oldest first, even
// when a page comes back out of order: callers read the newest verdict
// from the end of the list.
func TestPullCommentsOldestFirst(t *testing.T) {
	base := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	comment := func(i int) string {
		at := base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		return fmt.Sprintf(`{"body":"c%d","user":{"login":"rev"},"created_at":%q,"updated_at":%q}`, i, at, at)
	}
	var pages atomic.Int32
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/issues/7/comments") {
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
	got, err := c.PullComments(context.Background(), "acme", "app", 7)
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
}

// Comments written in the same second keep GitHub's order, and one with no
// created_at sorts first.
func TestPullCommentsSameTimeKeepsOrder(t *testing.T) {
	at := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC).Format(time.RFC3339)
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `[{"body":"a","created_at":%q},{"body":"b","created_at":%q},{"body":"none"},{"body":"c","created_at":%q}]`, at, at, at)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.PullComments(context.Background(), "acme", "app", 7)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, cm := range got {
		order = append(order, cm.Body)
	}
	if strings.Join(order, ",") != "none,a,b,c" {
		t.Fatalf("order %v, want none,a,b,c", order)
	}
}

// PullReviews sorts oldest first like PullComments: ties keep GitHub's
// order, and a review with no submitted_at (pending) sorts first.
func TestPullReviewsOldestFirst(t *testing.T) {
	base := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	at := func(m int) string { return base.Add(time.Duration(m) * time.Minute).Format(time.RFC3339) }
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/pulls/7/reviews") {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `[{"state":"APPROVED","commit_id":"c","submitted_at":%q},{"state":"CHANGES_REQUESTED","commit_id":"a","submitted_at":%q},{"state":"PENDING","commit_id":"p"},{"state":"COMMENTED","commit_id":"b","submitted_at":%q}]`,
			at(2), at(1), at(1))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.PullReviews(context.Background(), "acme", "app", 7)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, r := range got {
		order = append(order, r.CommitID)
	}
	if strings.Join(order, ",") != "p,a,b,c" {
		t.Fatalf("order %v, want p,a,b,c", order)
	}
}

// PullReviews reads each review's author_association (#1651), so outsiders'
// reviews can be skipped without a permission lookup.
func TestPullReviewsAuthorAssociation(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"state":"APPROVED","commit_id":"c","user":{"login":"rando"},"author_association":"NONE","submitted_at":"2026-11-01T10:00:00Z"},`+
			`{"state":"APPROVED","commit_id":"c","user":{"login":"rev"},"submitted_at":"2026-11-01T10:01:00Z"}]`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.PullReviews(context.Background(), "acme", "app", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].AuthorAssociation != "NONE" || got[1].AuthorAssociation != "" {
		t.Fatalf("reviews %+v, want NONE then no association", got)
	}
}

// PullReviews reads up to 10 pages of 100 reviews. With all ten full the
// newest may be missing, so it gives no list and ErrTooManyReviews; nine
// full pages and a short tenth are the whole list (#1675).
func TestPullReviewsTooMany(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name      string
		full, all int // full pages, then a last page with all%100 reviews
		wantErr   bool
	}{
		{"9 full pages and a short tenth", 9, 950, false},
		{"10 full pages", 10, 1050, true},
	} {
		var reads atomic.Int32
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reads.Add(1)
			page := 0
			fmt.Sscan(r.URL.Query().Get("page"), &page)
			n := 100
			if page > c.full {
				n = c.all - c.full*100
			}
			if page > c.full+1 {
				n = 0
			}
			var list []string
			for i := range n {
				list = append(list, fmt.Sprintf(`{"state":"COMMENTED","commit_id":"c%d-%d"}`, page, i))
			}
			fmt.Fprint(w, "["+strings.Join(list, ",")+"]")
		}))
		cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
		got, err := cl.PullReviews(context.Background(), "acme", "app", 7)
		srv.Close()
		if c.wantErr {
			if !errors.Is(err, ErrTooManyReviews) || got != nil {
				t.Errorf("%s: %d reviews, err %v; want none and ErrTooManyReviews", c.name, len(got), err)
			}
			if reads.Load() != 10 {
				t.Errorf("%s: %d pages read, want 10", c.name, reads.Load())
			}
			continue
		}
		if err != nil || len(got) != c.all {
			t.Errorf("%s: %d reviews, err %v; want %d", c.name, len(got), err, c.all)
		}
	}
}

// A pull request's opening time, and the account ID of each review's and
// comment's author, are read (#1991): who built a pull request is found
// from claims since it was opened, and an author is told by ID, which
// stays the same when the account is renamed.
func TestPullOpenedAndAuthorIDs(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pulls/7"):
			fmt.Fprint(w, `{"number":7,"created_at":"2026-11-01T09:00:00Z","user":{"login":"bob","id":5}}`)
		case strings.HasSuffix(r.URL.Path, "/pulls/7/reviews"):
			fmt.Fprint(w, `[{"state":"APPROVED","user":{"login":"rev","id":11},"submitted_at":"2026-11-01T10:00:00Z"},{"state":"APPROVED","user":{"login":"ghost"}}]`)
		case strings.HasSuffix(r.URL.Path, "/issues/7/comments"):
			fmt.Fprint(w, `[{"body":"hi","user":{"login":"lead","id":12},"created_at":"2026-11-01T10:00:00Z"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	ctx := context.Background()
	pd, err := c.GetPull(ctx, "acme", "app", 7)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC); !pd.CreatedAt.Equal(want) {
		t.Errorf("opened %v, want %v", pd.CreatedAt, want)
	}
	reviews, err := c.PullReviews(ctx, "acme", "app", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(reviews) != 2 || reviews[0].User.ID != 0 || reviews[1].User.ID != 11 {
		t.Errorf("review authors %+v, want ghost with no ID, then rev 11", reviews)
	}
	comments, err := c.PullComments(ctx, "acme", "app", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 || comments[0].User.ID != 12 {
		t.Errorf("comment authors %+v, want lead 12", comments)
	}
}
