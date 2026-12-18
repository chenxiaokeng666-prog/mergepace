package github

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

func setupJob(steps ...[2]string) cleanupJob {
	j := cleanupJob{Status: "completed", Conclusion: "failure"}
	for _, s := range steps {
		j.Steps = append(j.Steps, struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		}{s[0], "completed", s[1]})
	}
	return j
}

func TestSetupOnlyJobs(t *testing.T) {
	t.Parallel()
	ok := setupJob([2]string{"Set up job", "failure"}, [2]string{"Run tests", "skipped"}, [2]string{"Complete job", "success"})
	cases := []struct {
		name string
		jobs []cleanupJob
		want bool
	}{
		{"set up job failed", []cleanupJob{ok}, true},
		{"containers failed", []cleanupJob{setupJob([2]string{"Set up job", "success"}, [2]string{"Initialize containers", "failure"}, [2]string{"Run tests", "skipped"}, [2]string{"Post Run actions/checkout", "skipped"}, [2]string{"Complete job", "failure"})}, true},
		{"passed job beside it", []cleanupJob{{Status: "completed", Conclusion: "success"}, ok}, true},
		{"test step failed", []cleanupJob{setupJob([2]string{"Set up job", "success"}, [2]string{"Run tests", "failure"}, [2]string{"Complete job", "success"})}, false},
		{"test ran after setup failure", []cleanupJob{setupJob([2]string{"Set up job", "failure"}, [2]string{"Run tests", "success"})}, false},
		{"mix of setup and test failures", []cleanupJob{ok, setupJob([2]string{"Set up job", "success"}, [2]string{"Run tests", "failure"})}, false},
		{"no step shows it", []cleanupJob{{Status: "completed", Conclusion: "failure"}}, false},
		{"step unfinished", []cleanupJob{{Status: "completed", Conclusion: "failure", Steps: []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		}{{Name: "Set up job", Status: "in_progress"}}}}, false},
		{"cancelled job", []cleanupJob{{Status: "completed", Conclusion: "cancelled"}}, false},
		{"no jobs", nil, false},
	}
	for _, tc := range cases {
		if got := setupOnlyJobs(tc.jobs); got != tc.want {
			t.Errorf("%s: setupOnlyJobs = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestClientSetupOnly(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, jobs string
		status     int
		want, err  bool
	}{
		{"set up job failed", `{"total_count":1,"jobs":[{"status":"completed","conclusion":"failure","steps":[{"name":"Set up job","status":"completed","conclusion":"failure"},{"name":"Initialize containers","status":"completed","conclusion":"skipped"},{"name":"Test","status":"completed","conclusion":"skipped"}]}]}`, 200, true, false},
		{"test failed", `{"total_count":1,"jobs":[{"status":"completed","conclusion":"failure","steps":[{"name":"Set up job","status":"completed","conclusion":"success"},{"name":"Test","status":"completed","conclusion":"failure"}]}]}`, 200, false, false},
		{"more jobs than read", `{"total_count":9,"jobs":[{"status":"completed","conclusion":"failure","steps":[{"name":"Set up job","status":"completed","conclusion":"failure"}]}]}`, 200, false, false},
		{"unreadable job list", `{"message":"nope"}`, 500, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var jobReads atomic.Int32
			srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/check-runs"):
					fmt.Fprint(w, `{"total_count":1,"check_runs":[{"name":"test","status":"completed","conclusion":"failure","app":{"id":15368,"slug":"github-actions"}}]}`)
				case strings.HasSuffix(r.URL.Path, "/status"):
					fmt.Fprint(w, `{"state":"pending","total_count":0}`)
				case strings.HasSuffix(r.URL.Path, "/actions/runs"):
					fmt.Fprint(w, `{"total_count":1,"workflow_runs":[{"id":7,"status":"completed","conclusion":"failure","run_attempt":1}]}`)
				case strings.HasSuffix(r.URL.Path, "/jobs"):
					jobReads.Add(1)
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.jobs)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
			ctx := context.Background()
			ci, err := c.CommitCI(ctx, "o", "r", "abc", "", 0)
			if err != nil || ci.State != ChecksFailing {
				t.Fatalf("CommitCI = %+v, %v; want failing", ci, err)
			}
			runs, err := c.HeadRuns(ctx, "o", "r", "abc")
			if err != nil {
				t.Fatal(err)
			}
			got, err := c.SetupOnly(ctx, "o", "r", ci, runs)
			if got != tc.want || (err != nil) != tc.err {
				t.Errorf("SetupOnly = %v, %v; want %v (error %v)", got, err, tc.want, tc.err)
			}
			if !tc.err && jobReads.Load() != 1 {
				t.Errorf("job reads = %d, want 1 (the same as CleanupOnly)", jobReads.Load())
			}
		})
	}
}
