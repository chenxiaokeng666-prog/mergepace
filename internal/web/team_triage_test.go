package web

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/team"
)

// While triage is on, "What this repository needs" says so until an agent
// whose only role is triage starts it (one that also builds doesn't
// count), and the cost shows its daily starts; quiet when off.
func TestTriageMissing(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	if got := triageMissing("acme/app", cfg, nil); len(got) != 0 {
		t.Fatalf("triage off: %+v", got)
	}
	cfg.Triage = config.TriageOn
	cfg.TriageDaily = 6
	mixed := launcher.Launcher{ID: "m", Repo: "acme/app", Kind: "claude_code", Role: launcher.RoleBuilder,
		Roles: []launcher.Role{launcher.RoleBuilder, launcher.RoleTriage}, RunsAs: "octo"}
	got := triageMissing("acme/app", cfg, []launcher.Launcher{mixed})
	if len(got) != 1 || !strings.HasPrefix(got[0].Text, "Triage agent") || !strings.Contains(got[0].Text, "only the triage role") || got[0].Add == "" {
		t.Fatalf("on with only a launcher that also builds: %+v", got)
	}
	alone := launcher.Launcher{ID: "t", Repo: "acme/app", Kind: "claude_code", Role: launcher.RoleTriage}
	if got := triageMissing("acme/app", cfg, []launcher.Launcher{mixed, alone}); len(got) != 0 {
		t.Fatalf("a triage-only agent: %+v", got)
	}
	alone.Paused = true
	if got := triageMissing("acme/app", cfg, []launcher.Launcher{alone}); len(got) != 1 {
		t.Fatalf("a paused triage agent counts: %+v", got)
	}
	if got := teamCost(team.FullTeam, cfg); !slices.Contains(got, "Triage agent: one start for each issue someone without write access opens, up to 6 a day.") {
		t.Fatalf("the cost doesn't show triage: %v", got)
	}
	cfg.Triage = config.TriageOff
	for _, line := range teamCost(team.FullTeam, cfg) {
		if strings.HasPrefix(line, "Triage") {
			t.Fatalf("triage off, cost %q", line)
		}
	}
}

// The outside issues waiting for triage come from the saved triage_asked
// events, oldest first, without those already given a triage start (failed
// or limited ones don't count) or closed since, nor older than the
// lookback; starts that can't be read, a cut read, or no database start
// none (fail closed).
func TestTriageFacts(t *testing.T) {
	t.Parallel()
	const repo = "acme/app"
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	asked := func(n int, ago time.Duration) events.Event {
		return events.Event{Repo: repo, Kind: events.TriageAsked, Task: "#" + strconv.Itoa(n), Detail: strconv.Itoa(n), At: now.Add(-ago)}
	}
	db := &fakeLaunchers{saved: map[string]launcher.Launcher{}}
	db.starts = []launcher.Start{
		{Repo: repo, ID: "s-t1", Role: launcher.RoleTriage, Rule: string(dispatch.RuleTriage), Task: "#10", At: now.Add(-3 * 24 * time.Hour), Result: launcher.ResultSent},
		{Repo: repo, ID: "s-t2", Role: launcher.RoleTriage, Rule: string(dispatch.RuleTriage), Task: "#14", At: now.Add(-time.Hour), Result: launcher.ResultFailed},
	}
	app := &Server{Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler)}
	app.Launch.Store = db
	evs := []events.Event{
		asked(15, time.Hour), asked(14, 2*time.Hour), asked(10, 3*24*time.Hour+time.Hour), asked(11, 5*time.Hour),
		asked(12, 4*time.Hour), {Repo: repo, Kind: events.IssueClosed, Task: "#12", At: now.Add(-3 * time.Hour)},
		asked(9, 5*24*time.Hour), // older than the lookback
		asked(11, time.Minute),   // the same issue again: its first counts
	}
	var f dispatch.RepoFacts
	app.triageFacts(context.Background(), repo, &f, evs)
	if f.TriageUnread || !slices.Equal(f.TriageAsked, []int{11, 14, 15}) {
		t.Fatalf("facts %+v, want #11, #14, #15", f)
	}
	for name, read := range map[string]func() ([]launcher.Start, error){
		"unread": func() ([]launcher.Start, error) { return nil, errors.New("down") },
		"cut": func() ([]launcher.Start, error) {
			return make([]launcher.Start, launcher.MaxStartsRead), nil
		},
	} {
		app.Launch.Store = triageStartsStore{db, read}
		var unread dispatch.RepoFacts
		app.triageFacts(context.Background(), repo, &unread, evs)
		if !unread.TriageUnread || len(unread.TriageAsked) != 0 {
			t.Fatalf("starts %s: %+v", name, unread)
		}
	}
	var none dispatch.RepoFacts
	(&Server{Now: func() time.Time { return now }}).triageFacts(context.Background(), repo, &none, evs)
	if !none.TriageUnread {
		t.Fatal("no database: the facts must count as unread")
	}
}

// triageStartsStore is a fakeLaunchers whose RecentStarts answers read.
type triageStartsStore struct {
	*fakeLaunchers
	read func() ([]launcher.Start, error)
}

func (s triageStartsStore) RecentStarts(context.Context, string, time.Time) ([]launcher.Start, error) {
	return s.read()
}
