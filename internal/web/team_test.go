package web

import (
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/team"
)

// The recommended answer: Small team once a reviewer whose approvals count
// can serve the repository, else Just me; with review.other_person on and
// every reviewer running as a builder's person, Just me with why.
func TestRecommendTeam(t *testing.T) {
	t.Parallel()

	routine := func(id, runsAs string, roles ...launcher.Role) launcher.Launcher {
		return launcher.Launcher{ID: id, Repo: "acme/app", Kind: "claude_code", Role: roles[0], Roles: roles, RunsAs: runsAs}
	}
	worker := func(id string, role launcher.Role, by string, byID int64) launcher.Launcher {
		return launcher.Launcher{ID: id, Repo: "acme/app", Kind: launcher.KindWorker, Role: role, CreatedBy: by, CreatedByID: byID}
	}
	keyed := func(launcher.Launcher) bool { return true }
	noKey := func(launcher.Launcher) bool { return false }
	paused := routine("p", "octo", launcher.RoleBuilder, launcher.RoleReviewer)
	paused.Paused = true
	broken := worker("b", launcher.RoleReviewer, "alice", 7)
	broken.Broken = "never called in"
	for _, c := range []struct {
		name     string
		other    bool
		ls       []launcher.Launcher
		givesKey func(launcher.Launcher) bool
		want     team.Answer
		why      bool
		solo     bool // nobody but whoever opens a pull request can approve it
	}{
		{"nothing connected", false, nil, keyed, team.JustMe, false, false},
		{"one routine with approval keys", false, []launcher.Launcher{routine("r", "octo", launcher.RoleBuilder, launcher.RoleReviewer)}, keyed, team.SmallTeam, false, false},
		{"a routine whose reviewers get no key", false, []launcher.Launcher{routine("r", "octo", launcher.RoleBuilder, launcher.RoleReviewer)}, noKey, team.JustMe, false, false},
		{"a builder routine that would gain the reviewer", false, []launcher.Launcher{routine("r", "octo", launcher.RoleBuilder)}, keyed, team.SmallTeam, false, false},
		{"a paused routine", false, []launcher.Launcher{paused}, keyed, team.JustMe, false, false},
		{"a stopped reviewer worker", false, []launcher.Launcher{broken}, keyed, team.JustMe, false, false},
		{"a reviewer worker", false, []launcher.Launcher{worker("w", launcher.RoleReviewer, "Mergepace (a worker waited)", 0)}, noKey, team.SmallTeam, false, false},
		{"a builder worker only", false, []launcher.Launcher{worker("w", launcher.RoleBuilder, "octo", 1)}, keyed, team.JustMe, false, false},
		{"other person: a solo owner's routine", true, []launcher.Launcher{routine("r", "octo", launcher.RoleBuilder, launcher.RoleReviewer)}, keyed, team.JustMe, true, false},
		{"other person: a reviewer nobody is known to run", true, []launcher.Launcher{routine("r", "octo", launcher.RoleBuilder), worker("w", launcher.RoleReviewer, "Mergepace (a worker waited)", 0)}, noKey, team.JustMe, true, false},
		{"other person: someone else's reviewer", true, []launcher.Launcher{routine("r", "octo", launcher.RoleBuilder), worker("w", launcher.RoleReviewer, "alice", 7)}, noKey, team.SmallTeam, false, false},
		// #2760: Just me's "I'll approve" can't be met when nobody but the
		// pull request's opener can approve, so it is never recommended.
		{"solo: nothing connected", false, nil, keyed, team.SmallTeam, true, true},
		{"solo: a routine whose reviewers get no key", false, []launcher.Launcher{routine("r", "octo", launcher.RoleBuilder, launcher.RoleReviewer)}, noKey, team.SmallTeam, true, true},
		{"solo: one routine with approval keys", false, []launcher.Launcher{routine("r", "octo", launcher.RoleBuilder, launcher.RoleReviewer)}, keyed, team.SmallTeam, false, true},
		{"solo, other person: a solo owner's routine", true, []launcher.Launcher{routine("r", "octo", launcher.RoleBuilder, launcher.RoleReviewer)}, keyed, team.SmallTeam, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.Merge.Review.OtherPerson = c.other
			got, why := recommendTeam(cfg, c.ls, c.givesKey, c.solo)
			if got != c.want || (why != "") != c.why || (c.solo && c.why && !strings.Contains(why, noApproversSentence)) {
				t.Fatalf("got %s, why %q; want %s (why: %v)", got, why, c.want, c.why)
			}
		})
	}
}

// A role the team in force needs that no launcher starts joins "What this
// repository needs" with its Add: "Your team" again when a launcher would
// take it from the answer, else "Add agents".
func TestTeamMissing(t *testing.T) {
	t.Parallel()

	full, err := team.Apply(config.Default(), nil, team.FullTeam)
	if err != nil {
		t.Fatal(err)
	}
	cfg := full.Config
	if got := teamMissing("acme/app", cfg, nil); len(got) != 2 || got[0].Add != "/r/acme/app/team#add" ||
		!strings.HasPrefix(got[0].Text, "Planner agent") || !strings.HasPrefix(got[1].Text, "Improver agent") {
		t.Fatalf("nothing connected: %+v", got)
	}
	r := launcher.Launcher{ID: "r", Repo: "acme/app", Kind: "claude_code", Role: launcher.RoleBuilder,
		Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer, launcher.RolePlanner}, RunsAs: "octo"}
	if got := teamMissing("acme/app", cfg, []launcher.Launcher{r}); len(got) != 1 || got[0].Add != "/r/acme/app/team?team=full_team#team" ||
		!strings.HasPrefix(got[0].Text, "Improver agent") {
		t.Fatalf("a routine without the improver: %+v", got)
	}
	r.Paused = true
	if got := teamMissing("acme/app", cfg, []launcher.Launcher{r}); len(got) != 2 {
		t.Fatalf("a paused routine starts nothing: %+v", got)
	}
	just, _ := team.Apply(config.Default(), nil, team.JustMe)
	if got := teamMissing("acme/app", just.Config, nil); len(got) != 0 {
		t.Fatalf("Just me needs no planner or improver: %+v", got)
	}
}

// The version changes with what an answer reads: the rules, the planner,
// the improver and each launcher's roles.
func TestTeamVersion(t *testing.T) {
	t.Parallel()

	cfg := config.Default()
	l := launcher.Launcher{ID: "r", Role: launcher.RoleBuilder}
	v := teamVersion(cfg, []launcher.Launcher{l})
	l2 := l
	l2.Roles = []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer}
	cfg2 := cfg
	cfg2.Planner = config.PlannerQuestions
	for name, got := range map[string]string{
		"roles":   teamVersion(cfg, []launcher.Launcher{l2}),
		"planner": teamVersion(cfg2, []launcher.Launcher{l}),
		"removed": teamVersion(cfg, nil),
	} {
		if got == v {
			t.Errorf("%s: same version", name)
		}
	}
	if teamVersion(cfg, []launcher.Launcher{l}) != v {
		t.Error("not stable")
	}
}

// #2784: a routine whose reviewers get no approval key is named as the
// problem, with the fix, not "A reviewer agent approves them instead".
func TestRecommendTeamSoloNoKey(t *testing.T) {
	t.Parallel()

	r := launcher.Launcher{ID: "r", Repo: "acme/app", Kind: "claude_code", Role: launcher.RoleBuilder,
		Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleReviewer}}
	got, why := recommendTeam(config.Default(), []launcher.Launcher{r}, func(launcher.Launcher) bool { return false }, true)
	if got != team.SmallTeam || why != teamWhySoloNoKey || strings.Contains(why, "approves them instead") || !strings.Contains(why, "account the routine runs as") {
		t.Fatalf("got %s, %q", got, why)
	}
	if _, why = recommendTeam(config.Default(), nil, nil, true); why != teamWhySolo {
		t.Fatalf("nothing connected: %q", why)
	}
}
