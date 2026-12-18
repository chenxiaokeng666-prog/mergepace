package web

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/stuck"
)

// unreadHost serves one ready issue with the given body, or a failing list.
func unreadHost(t *testing.T, body string, fail bool) *github.Client {
	t.Helper()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/app/issues" && !fail {
			io.WriteString(w, `[{"number":9,"title":"x","body":`+body+`,"author_association":"MEMBER","created_at":"2026-11-20T10:00:00Z"}]`)
			return
		}
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	return &github.Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
}

// A ready task whose Paths line can't be read is a paths_unread item of
// Stuck now with its ref and since; a readable one shows none, and tasks
// that can't be read show nothing (#3562).
func TestStuckNowPathsUnread(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		body string
		fail bool
		want bool
	}{
		{"unreadable", `"Paths: a/x.go, and their _test.go files"`, false, true},
		{"readable", `"Paths: a/x.go"`, false, false},
		{"tasks unreadable", `""`, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, app, _ := mergeSite(t)
			app.Router.Src = unreadHost(t, tc.body, tc.fail)
			app.Router.Now = func() time.Time { return time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC) }
			var got []stuck.Item
			for _, it := range app.stuckNow(context.Background(), "acme/app", route.Status{}, &route.Queue{}) {
				if it.Kind == stuck.PathsUnread {
					got = append(got, it)
				}
			}
			if !tc.want {
				if len(got) != 0 {
					t.Fatalf("got %+v, want no paths_unread item", got)
				}
				return
			}
			since := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
			if len(got) != 1 || got[0].Ref != "#9" || !got[0].Since.Equal(since) {
				t.Fatalf("got %+v, want one paths_unread for #9 since %v", got, since)
			}
		})
	}
}

// A task that waits only for an open issue that isn't a task is a
// waiting_not_task item of Stuck now (#4394); one that waits for a ref that
// can't be read is not.
func TestStuckNowWaitingNotTask(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		state int // status of GET issue #31
		want  bool
	}{
		{"open, not a task", http.StatusOK, true},
		{"can't read it", http.StatusInternalServerError, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, app, _ := mergeSite(t)
			srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/acme/app/issues":
					io.WriteString(w, `[{"number":9,"title":"x","body":"Paths: a/x.go\nAfter: #31","author_association":"MEMBER","created_at":"2026-11-20T10:00:00Z"}]`)
				case "/repos/acme/app/issues/31":
					if tc.state != http.StatusOK {
						http.Error(w, "no", tc.state)
						return
					}
					io.WriteString(w, `{"number":31,"state":"open"}`)
				case "/repos/acme/app":
					io.WriteString(w, `{"full_name":"acme/app","default_branch":"main"}`)
				case "/repos/acme/app/pulls":
					io.WriteString(w, `[]`)
				default:
					http.Error(w, "no", http.StatusInternalServerError)
				}
			}))
			t.Cleanup(srv.Close)
			app.Router.Src = &github.Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
			app.Router.Now = func() time.Time { return time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC) }
			var got []stuck.Item
			for _, it := range app.stuckNow(context.Background(), "acme/app", route.Status{}, &route.Queue{}) {
				if it.Kind == stuck.WaitingNotTask {
					got = append(got, it)
				}
			}
			if !tc.want {
				if len(got) != 0 {
					t.Fatalf("got %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].Ref != "#9" || got[0].Why != "#9 waits for #31, which isn't a task for agents." {
				t.Fatalf("got %+v, want one waiting_not_task for #9", got)
			}
		})
	}
}
