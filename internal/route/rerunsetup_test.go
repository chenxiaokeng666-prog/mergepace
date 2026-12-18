package route

import (
	"context"
	"testing"

	"github.com/mergepace/mergepace/internal/github"
)

func TestSetupFailedRun(t *testing.T) {
	t.Parallel()
	ok := github.Run{ID: 1, HeadSHA: "abc", Conclusion: "failure", RunAttempt: 1}
	if !SetupFailedRun(ok) {
		t.Fatal("first-attempt failure should be a candidate")
	}
	for name, mod := range map[string]func(*github.Run){
		"second attempt": func(r *github.Run) { r.RunAttempt = 2 },
		"success":        func(r *github.Run) { r.Conclusion = "success" },
		"cancelled":      func(r *github.Run) { r.Conclusion = "cancelled" },
		"no sha":         func(r *github.Run) { r.HeadSHA = "" },
		"no id":          func(r *github.Run) { r.ID = 0 },
	} {
		r := ok
		mod(&r)
		if SetupFailedRun(r) {
			t.Errorf("%s: must not be a candidate", name)
		}
	}
}

// Without the setup read, or on a nil router, nothing is asked.
func TestRerunSetupPullFailsClosed(t *testing.T) {
	t.Parallel()
	run := github.Run{ID: 1, HeadSHA: "abc", Conclusion: "failure", RunAttempt: 1}
	var r *Router
	if _, asked, err := r.RerunSetupPull(context.Background(), "a/b", run, 1, nil, func(context.Context) (bool, error) { return true, nil }, nil); asked || err != nil {
		t.Fatalf("nil router asked=%v err=%v", asked, err)
	}
	r = &Router{}
	if _, asked, _ := r.RerunSetupPull(context.Background(), "a/b", run, 1, nil, nil, nil); asked {
		t.Fatal("no setup read: must not ask")
	}
}
