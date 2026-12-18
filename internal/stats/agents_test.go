package stats

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// withAgent adds an event made by agent (an agent name or an account).
func (f *fixture) withAgent(m int, kind, agent string, pr int, task, detail string) *fixture {
	f.add(m, kind, pr, task, detail)
	f.evs[len(f.evs)-1].Agent = agent
	return f
}

func agentRows(evs []Event, now time.Time) []string {
	parts := Timeline(evs, now)
	pulls := Pulls(evs, parts, now)
	var out []string
	for _, a := range Agents(evs, pulls, now) {
		out = append(out, fmt.Sprintf("%s %s acct=%v taken %d back %d prs %d merged %d asked %d reviews %d",
			a.Date.Format("01-02"), a.Agent, a.Account, a.TasksTaken, a.TasksGivenBack, a.PRs, a.Merged, a.ChangesAsked, a.Reviews))
	}
	return out
}

func TestAgents(t *testing.T) {
	for _, c := range []struct {
		name string
		f    *fixture
		want []string
	}{
		{"two runs of one agent are one row", new(fixture).
			withAgent(0, events.ClaimGranted, "octo/Builder-A-s-7f3c", 0, "#1", "").
			withAgent(1, events.PROpened, "octo", 10, "#1", "agent b1").
			withAgent(5, events.PRMerged, "octo", 10, "#1", "agent b1").
			withAgent(10, events.ClaimGranted, "octo/builder-a-s-91d2", 0, "#2", "").
			withAgent(11, events.PROpened, "octo", 11, "#2", "agent b2"),
			[]string{"11-01 octo/builder-a acct=false taken 2 back 0 prs 2 merged 1 asked 0 reviews 0"}},
		{"attributed by claim: the last one held before it opened", new(fixture).
			withAgent(0, events.ClaimGranted, "x/a-s-1111", 0, "#1", "").
			withAgent(1, events.ClaimReleased, "x/a-s-1111", 0, "#1", "").
			withAgent(2, events.ClaimGranted, "x/b-s-2222", 0, "#1", "").
			withAgent(3, events.PROpened, "octo", 10, "#1", "agent b").
			withAgent(4, events.CanMerge, "x/c", 10, "", "yes"),
			[]string{
				"11-01 x/a acct=false taken 1 back 0 prs 0 merged 0 asked 0 reviews 0", // a PR for the task opened within an hour
				"11-01 x/b acct=false taken 1 back 0 prs 1 merged 0 asked 0 reviews 0"}},
		{"attributed by can_merge: the first agent that asked", new(fixture).
			withAgent(0, events.PROpened, "octo", 10, "", "agent b").
			withAgent(1, events.CanMerge, "x/first-s-aaaa", 10, "", "not_yet").
			withAgent(2, events.CanMerge, "x/second", 10, "", "yes").
			withAgent(3, events.PRMerged, "octo", 10, "", "agent b"),
			[]string{"11-01 x/first acct=false taken 0 back 0 prs 1 merged 1 asked 0 reviews 0"}},
		{"attributed by account: not through Mergepace, apart", new(fixture).
			withAgent(0, events.PROpened, "Octo-Bot", 10, "", "agent b").
			withAgent(3, events.PRMerged, "Octo-Bot", 10, "", "agent b").
			withAgent(4, events.ClaimGranted, "octo-bot", 0, "#9", ""),
			[]string{
				"11-01 octo-bot acct=false taken 1 back 0 prs 0 merged 0 asked 0 reviews 0",
				"11-01 octo-bot acct=true taken 0 back 0 prs 1 merged 1 asked 0 reviews 0"}},
		{"a takeover is not a task taken; given back is counted", new(fixture).
			withAgent(0, events.ClaimGranted, "x/a-s-1111", 0, "#1", "").
			withAgent(1, events.ClaimReleased, "x/a-s-1111", 0, "#1", "takeover").
			withAgent(1, events.ClaimGranted, "x/a-s-2222", 0, "#1", "from x/a-s-1111").
			withAgent(5, events.ClaimReleased, "x/a-s-2222", 0, "#1", ""),
			[]string{"11-01 x/a acct=false taken 1 back 1 prs 0 merged 0 asked 0 reviews 0"}},
		{"given back after a pull request opened: not given back", new(fixture).
			withAgent(0, events.ClaimGranted, "x/a-s-1111", 0, "#1", "").
			withAgent(5, events.ClaimReleased, "x/a-s-1111", 0, "#1", "").
			withAgent(6, events.PROpened, "octo", 10, "#1", "agent a"),
			[]string{"11-01 x/a acct=false taken 1 back 0 prs 1 merged 0 asked 0 reviews 0"}},
		{"approved events count for the agent; code host reviews do not", new(fixture).
			withAgent(0, events.Approved, "x/rev-s-3333", 10, "", "aaaaaaaaaaaa").
			withAgent(1, events.Approved, "x/rev-s-4444", 11, "", "bbbbbbbbbbbb").
			withAgent(2, Review, "alice", 10, "", "approved aaaaaaaaaaaa"),
			[]string{"11-01 x/rev acct=false taken 0 back 0 prs 0 merged 0 asked 0 reviews 2"}},
		{"changes asked count on merged pull requests", new(fixture).
			withAgent(0, events.ClaimGranted, "x/a", 0, "#1", "").
			withAgent(1, events.PROpened, "octo", 10, "#1", "agent b").
			withAgent(2, Review, "alice", 10, "", "changes_asked aaaaaaaaaaaa").
			withAgent(3, PRPushed, "", 10, "", "bbbbbbbbbbbb").
			withAgent(4, events.PRMerged, "octo", 10, "#1", "agent b"),
			[]string{"11-01 x/a acct=false taken 1 back 0 prs 1 merged 1 asked 1 reviews 0"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := agentRows(c.f.evs, at(60))
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

func TestPullAgent(t *testing.T) {
	t.Parallel()
	f := new(fixture).
		withAgent(0, events.ClaimGranted, "x/a-s-1111", 0, "#1", "").
		withAgent(1, events.PROpened, "octo", 10, "#1", "agent b").
		withAgent(2, events.PROpened, "Octo-Bot", 11, "", "agent c")
	pulls := Pulls(f.evs, Timeline(f.evs, at(60)), at(60))
	if len(pulls) != 2 || pulls[0].Agent != "x/a" || pulls[0].Account != "" || pulls[1].Agent != "" || pulls[1].Account != "octo-bot" {
		t.Errorf("got %+v", pulls)
	}
}

func TestAgentsTimeToMerge(t *testing.T) {
	t.Parallel()
	f := new(fixture).
		withAgent(0, events.ClaimGranted, "x/a", 0, "#1", "").
		withAgent(1, events.PROpened, "octo", 10, "#1", "agent b").
		withAgent(41, events.PRMerged, "octo", 10, "#1", "agent b")
	pulls := Pulls(f.evs, Timeline(f.evs, at(60)), at(60))
	rows := Agents(f.evs, pulls, at(60))
	var h Histogram
	h.Add(40 * time.Minute)
	if len(rows) != 1 || rows[0].TimeToMerge != h {
		t.Errorf("got %+v", rows)
	}
}

func TestAgentsTimeToMergeLeavesStoppedHoursOut(t *testing.T) {
	t.Parallel()
	f := new(fixture).
		withAgent(0, events.ClaimGranted, "x/a", 0, "#1", "").
		withAgent(1, events.PROpened, "octo", 10, "#1", "agent b").
		withAgent(41, events.PRMerged, "octo", 10, "#1", "agent b")
	pulls := Pulls(f.evs, Timeline(f.evs, at(60)), at(60))
	rows := Agents(f.evs, pulls, at(60), events.StopPeriod{From: at(11), To: at(31)})
	if want := hist(20 * time.Minute); len(rows) != 1 || rows[0].TimeToMerge != want {
		t.Errorf("got %+v, want 20 minutes", rows)
	}
}

func TestHostReviews(t *testing.T) {
	t.Parallel()
	f := new(fixture).
		withAgent(0, Review, "Alice", 10, "", "approved aaaaaaaaaaaa").
		withAgent(1, Review, "alice", 10, "", "changes_asked bbbbbbbbbbbb").
		withAgent(2, Review, "alice", 11, "", "approved cccccccccccc").
		withAgent(3, Review, "bob", 11, "", "commented dddddddddddd").
		withAgent(4, events.Approved, "x/rev", 11, "", "cccccccccccc")
	got := HostReviews(f.evs, at(60))
	if len(got) != 1 || got[0].Account != "alice" || got[0].Approved != 2 || got[0].ChangesAsked != 1 {
		t.Errorf("got %+v", got)
	}
	if got := HostReviews(f.evs, at(0)); len(got) != 1 || got[0].Approved != 1 || got[0].ChangesAsked != 0 {
		t.Errorf("as of minute 0: %+v", got)
	}
}

func TestHostReviewsRepoSpelling(t *testing.T) {
	t.Parallel()
	f := new(fixture).
		withAgent(0, Review, "alice", 10, "", "approved aaaaaaaaaaaa").
		withAgent(1, Review, "bob", 10, "", "approved bbbbbbbbbbbb").
		withAgent(2, Review, "alice", 11, "", "changes_asked cccccccccccc")
	f.evs[0].Repo = "Acme/App"
	f.evs[2].Repo = "ACME/APP"
	got := HostReviews(f.evs, at(60))
	if len(got) != 2 {
		t.Fatalf("got %d rows, want 2 (one per account): %+v", len(got), got)
	}
	for _, d := range got {
		if d.Repo != "Acme/App" {
			t.Errorf("%s: repo %q, want the first event's spelling %q", d.Account, d.Repo, "Acme/App")
		}
	}
	if got[0].Account != "alice" || got[0].Approved != 1 || got[0].ChangesAsked != 1 {
		t.Errorf("alice: got %+v, want one row with both reviews", got[0])
	}
}
