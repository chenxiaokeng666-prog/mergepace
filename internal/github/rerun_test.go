package github

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/integration"
)

// rerunFake answers the rerun-failed-jobs call with status and records
// every request.
func rerunFake(t *testing.T, status int) (*Client, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var calls []string
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if status >= 400 {
			http.Error(w, `{"message":"SECRET-BODY"}`, status)
			return
		}
		w.WriteHeader(status)
	}))
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), RepoToken: func(context.Context, string, string) (string, error) { return "ghs_installation", nil }}
	return c, &calls
}

func TestRerunFailedJobs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		status int
		want   RerunResult
	}{
		{http.StatusCreated, RerunStarted},
		{http.StatusAccepted, RerunStarted},
		{http.StatusOK, RerunFailed},
		{http.StatusNoContent, RerunFailed},
		{http.StatusForbidden, RerunNotAllowed},
		{http.StatusNotFound, RerunNotAllowed},
		{http.StatusUnprocessableEntity, RerunFailed},
		{http.StatusInternalServerError, RerunFailed},
	} {
		t.Run(http.StatusText(c.status), func(t *testing.T) {
			t.Parallel()
			cl, calls := rerunFake(t, c.status)
			got, err := cl.RerunFailedJobs(context.Background(), "acme/app", 987)
			if got != c.want || (err != nil) != (c.want != RerunStarted) {
				t.Fatalf("status %d: got %q, %v; want %q", c.status, got, err, c.want)
			}
			if err != nil && strings.Contains(err.Error(), "SECRET-BODY") {
				t.Errorf("GitHub's answer shows: %v", err)
			}
			if len(*calls) != 1 || (*calls)[0] != "POST /repos/acme/app/actions/runs/987/rerun-failed-jobs" {
				t.Fatalf("calls %q, want exactly one POST to rerun-failed-jobs", *calls)
			}
		})
	}
}

func TestRerunFailedJobsRefusesBadInput(t *testing.T) {
	t.Parallel()
	cl, calls := rerunFake(t, http.StatusCreated)
	for _, c := range []struct {
		repo string
		run  int64
	}{{"acme", 1}, {"acme/..", 1}, {"acme/app", 0}, {"acme/app", -3}} {
		if got, err := cl.RerunFailedJobs(context.Background(), c.repo, c.run); got != RerunFailed || err == nil {
			t.Errorf("RerunFailedJobs(%q, %d) = %q, %v; want failed", c.repo, c.run, got, err)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("bad input reached GitHub: %q", *calls)
	}
}

// #3772: a re-run that gets no token takes its call back once, not twice.
func TestRerunFailedJobsNoTokenTakesCallBackOnce(t *testing.T) {
	t.Parallel()
	cl, calls := rerunFake(t, http.StatusCreated)
	noToken := false
	cl.RepoToken = func(context.Context, string, string) (string, error) {
		if noToken {
			return "", errors.New("no token")
		}
		return "ghs_installation", nil
	}
	ctx := integration.WithCaller(context.Background(), "rerun")
	if got, err := cl.RerunFailedJobs(ctx, "acme/app", 987); got != RerunStarted || err != nil {
		t.Fatalf("first re-run: %q, %v", got, err)
	}
	noToken = true
	if got, err := cl.RerunFailedJobs(ctx, "acme/app", 987); got != RerunFailed || err == nil {
		t.Fatalf("no token: %q, %v; want failed", got, err)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls %q, want only the first", *calls)
	}
	u, ok := cl.HourUse(ctx, "acme", "app")
	if !ok || u.Calls["rerun"] != 1 {
		t.Fatalf("counted %v (%v), want 1 call for the one that was sent", u.Calls, ok)
	}
}
