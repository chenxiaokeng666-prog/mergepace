package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// commitsHost lists n commits for pull request 7, page by page; commit i
// is written by "Author<i%3>" (account ID 100+i%3) and committed by
// "web-flow" (account ID 9), except every
// fifth commit, whose author and committer link to no account.
func commitsHost(t *testing.T, n int, status int) (*Client, *int) {
	t.Helper()
	reads := 0
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/pulls/7/commits" {
			http.NotFound(w, r)
			return
		}
		reads++
		if status != 0 {
			http.Error(w, `{"message":"nope"}`, status)
			return
		}
		per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if per != 100 || page < 1 {
			t.Errorf("read %s, want per_page=100 and a page", r.URL)
		}
		var items []string
		for i := (page - 1) * per; i < page*per && i < n && i < pullCommitsMax; i++ {
			if i%5 == 4 {
				items = append(items, `{"sha":"x","author":null,"committer":null}`)
				continue
			}
			items = append(items, fmt.Sprintf(`{"sha":"x","author":{"login":"Author%d","id":%d},"committer":{"login":"web-flow","id":9}}`, i%3, 100+i%3))
		}
		fmt.Fprintf(w, "[%s]", strings.Join(items, ","))
	}))
	return &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}, &reads
}

// people joins PullCommitPeople's answer as "login:id" words.
func people(ps []CommitPerson) string {
	var out []string
	for _, p := range ps {
		out = append(out, fmt.Sprintf("%s:%d", p.Login, p.ID))
	}
	return strings.Join(out, " ")
}

func TestPullCommitPeople(t *testing.T) {
	t.Parallel()
	c, reads := commitsHost(t, 120, 0)
	got, err := c.PullCommitPeople(context.Background(), "o", "r", 7)
	if err != nil {
		t.Fatal(err)
	}
	if want := "author0:100 author1:101 author2:102 web-flow:9"; people(got) != want {
		t.Errorf("got %v, want %s", got, want)
	}
	if *reads != 2 {
		t.Errorf("%d reads, want 2 (100 a page)", *reads)
	}
}

func TestPullCommitPeopleOneCommit(t *testing.T) {
	t.Parallel()
	c, reads := commitsHost(t, 1, 0)
	got, err := c.PullCommitPeople(context.Background(), "o", "r", 7)
	if err != nil {
		t.Fatal(err)
	}
	if want := "author0:100 web-flow:9"; people(got) != want {
		t.Errorf("got %v, want %s", got, want)
	}
	if *reads != 1 {
		t.Errorf("%d reads, want 1", *reads)
	}
}

func TestPullCommitPeopleTooMany(t *testing.T) {
	t.Parallel()
	for _, n := range []int{250, 400} {
		c, reads := commitsHost(t, n, 0)
		got, err := c.PullCommitPeople(context.Background(), "o", "r", 7)
		if !errors.Is(err, ErrTooManyCommits) {
			t.Errorf("%d commits: err %v, want ErrTooManyCommits", n, err)
		}
		if len(got) == 0 {
			t.Errorf("%d commits: no people, want those of the commits listed", n)
		}
		if *reads != 3 {
			t.Errorf("%d commits: %d reads, want 3", n, *reads)
		}
	}
}

func TestPullCommitPeopleReadFails(t *testing.T) {
	t.Parallel()
	c, _ := commitsHost(t, 3, http.StatusNotFound)
	if got, err := c.PullCommitPeople(context.Background(), "o", "r", 7); err == nil || errors.Is(err, ErrTooManyCommits) {
		t.Errorf("got %v, %v; want the read's error", got, err)
	}
}

// TestPullCommitPeopleIDs: each account comes with its ID (#2287), so a
// login GitHub now shows under another name is still told apart by it: one
// account under two logins is listed under each, two accounts under one
// login are listed twice, and an account with an ID but no login still
// counts by its ID.
func TestPullCommitPeopleIDs(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[
			{"author":{"login":"Old","id":5},"committer":{"login":"web-flow","id":9}},
			{"author":{"login":"new","id":5},"committer":{"login":"web-flow","id":9}},
			{"author":{"login":"Old","id":6},"committer":null},
			{"author":{"login":"","id":7},"committer":{"login":"","id":0}}
		]`)
	}))
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.PullCommitPeople(context.Background(), "o", "r", 7)
	if err != nil {
		t.Fatal(err)
	}
	if want := ":7 new:5 old:5 old:6 web-flow:9"; people(got) != want {
		t.Errorf("got %s, want %s", people(got), want)
	}
}
