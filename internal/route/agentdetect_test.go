package route

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/settings"
)

// A repository's own agent branch prefix (its saved settings) makes its
// pull request an agent's for routing and pace, while another repository on
// the same server keeps the server's lists. A fork's branch never counts.
func TestRouterAgentPullsFollowRepositorySettings(t *testing.T) {
	pr := func(n int, ref, repo string) github.PullRequest {
		var p github.PullRequest
		p.Number, p.Head.Ref, p.User.Login = n, ref, "octo"
		p.Head.Repo, p.Base.Repo = &github.Repo{FullName: repo}, &github.Repo{FullName: "acme/app"}
		return p
	}
	f := baseFake()
	f.open = []github.PullRequest{pr(7, "bot/one", "acme/app"), pr(8, "bot/two", "someone/app")}
	r := newRouter(t, f)
	prefs := &settings.Store{Base: r.Config}
	st := settings.From("acme/app", r.Config)
	st.AgentBranchPrefixes = []string{"bot/"}
	st.UpdatedAt = time.Now()
	if err := prefs.Set(st); err != nil {
		t.Fatal(err)
	}
	r.ConfigFor = func(repo string) (config.Config, error) { return prefs.Config(repo), nil }
	for repo, want := range map[string]int{"acme/app": 1, "acme/other": 0} {
		s, err := r.Status(context.Background(), repo)
		if err != nil {
			t.Fatal(err)
		}
		if s.AgentPulls != want {
			t.Errorf("%s: %d open agent pull requests, want %d", repo, s.AgentPulls, want)
		}
	}
}
