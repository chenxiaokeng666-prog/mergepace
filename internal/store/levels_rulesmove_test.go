package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agentrules"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/settings"
)

// putRules saves r's settings row with rules and refs as its own lists.
func putRules(t *testing.T, db *DB, r Repository, rules []agentrules.Block, refs []agentrules.Reference) settings.Settings {
	t.Helper()
	st := settings.Settings{Repo: r.Name, Label: "ready", MinAgents: 1, MaxAgents: 3, TargetMergeHours: 1, ClaimMinutes: 45,
		UpdatedAt: time.Now().UTC(), Host: r.Host, RepoID: r.RepoID, AgentRules: rules, AgentReferences: refs}
	if _, err := db.PutSettings(context.Background(), st, 0); err != nil {
		t.Fatal(err)
	}
	return st
}

// A move adds the block at the organization and removes it from each
// repository in one step: the settings version and the counter of saved
// settings move once, every level touched gets one audit entry, and open
// pull requests are queued for a recheck.
func TestMoveRules(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	small := agentrules.Block{Title: "Small PRs", Text: "Keep them small."}
	other := agentrules.Block{Title: "Tests", Text: "Add tests."}
	a := putRules(t, db, appRepo, []agentrules.Block{small, other}, nil)
	w := putRules(t, db, webRepo, []agentrules.Block{small}, nil)
	v0, _ := db.SettingsVersion(ctx)
	c0, _ := db.SettingsChanges(ctx)
	at := time.Date(2026, 12, 4, 9, 30, 0, 0, time.UTC)
	m := RulesMove{
		Level: orgRef(appRepo), Who: bob, Summary: "Moved “Small PRs” to organization fabrikam.", At: at,
		Change: Change{Setting: levels.AgentRules, Op: SetValue, Value: []agentrules.Block{small}, Summary: "Moved “Small PRs” here from 2 repositories."},
		Repos: []RulesMoveRepo{
			{Name: "fabrikam/app", Fingerprint: RulesFingerprint(a.AgentRules, nil), Rules: []agentrules.Block{other}},
			{Name: "fabrikam/web", Fingerprint: RulesFingerprint(w.AgentRules, nil)},
		},
	}
	noTime := m
	noTime.At = time.Time{}
	if err := db.MoveRules(ctx, noTime); err == nil {
		t.Fatal("a move with no time was taken")
	}
	if err := db.MoveRules(ctx, m); err != nil {
		t.Fatal(err)
	}
	if v, _ := db.SettingsVersion(ctx); v != v0+1 {
		t.Errorf("settings version %d, want %d", v, v0+1)
	}
	if c, _ := db.SettingsChanges(ctx); c != c0+1 {
		t.Errorf("settings changes %d, want %d", c, c0+1)
	}
	chain, err := db.ReadChain(ctx, appRepo)
	if err != nil || chain.Org == nil {
		t.Fatalf("chain: %+v %v", chain, err)
	}
	if got, _ := chain.Org.Level.Settings[levels.AgentRules].Value.([]agentrules.Block); len(got) != 1 || got[0].Title != "Small PRs" {
		t.Errorf("organization's rules: %+v", got)
	}
	if row, _, _ := db.SettingsRow(ctx, "fabrikam/app"); len(row.Settings.AgentRules) != 1 || row.Settings.AgentRules[0].Title != "Tests" || row.Settings.UpdatedBy != "bob" || !row.Settings.UpdatedAt.Equal(at) {
		t.Errorf("fabrikam/app after: %+v at %v", row.Settings.AgentRules, row.Settings.UpdatedAt)
	}
	if row, _, _ := db.SettingsRow(ctx, "fabrikam/web"); len(row.Settings.AgentRules) != 0 {
		t.Errorf("fabrikam/web after: %+v", row.Settings.AgentRules)
	}
	for _, ref := range []levels.Ref{orgRef(appRepo), repoRef(appRepo), repoRef(webRepo)} {
		list, _ := db.AuditFor(ctx, ref, 10)
		if len(list) != 1 || list[0].By != bob {
			t.Errorf("audit of %s: %+v", ref.Name, list)
		}
	}
	var queued int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM level_rechecks WHERE level_key IN ($1, $2)`,
		RepoKey(appRepo.Host, appRepo.RepoID), RepoKey(webRepo.Host, webRepo.RepoID)).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued != 2 {
		t.Errorf("rechecks queued for the repositories: %d, want 2", queued)
	}
}

// A repository whose own rules changed since the preview, or a level whose
// rules did, refuses the whole move: nothing is written anywhere.
func TestMoveRulesRefusedWhenChanged(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	ref := agentrules.Reference{Source: "web", Address: "https://docs.example.com/style", Title: "Style"}
	a := putRules(t, db, appRepo, nil, []agentrules.Reference{ref})
	stale := RulesFingerprint(a.AgentRules, a.AgentReferences)
	putRules(t, db, webRepo, nil, []agentrules.Reference{ref})
	// fabrikam/app's rules change after the preview.
	row, _, _ := db.SettingsRow(ctx, "fabrikam/app")
	row.Settings.AgentRules = []agentrules.Block{{Title: "New", Text: "Added meanwhile."}}
	if _, err := db.PutSettings(ctx, row.Settings, row.Version); err != nil {
		t.Fatal(err)
	}
	w, _, _ := db.SettingsRow(ctx, "fabrikam/web")
	m := RulesMove{
		Level: orgRef(appRepo), Who: bob, Summary: "Moved “Style” to organization fabrikam.", At: time.Now(),
		Change: Change{Setting: levels.References, Op: SetValue, Value: []agentrules.Reference{ref}},
		Repos: []RulesMoveRepo{
			{Name: "fabrikam/app", Fingerprint: stale},
			{Name: "fabrikam/web", Fingerprint: RulesFingerprint(nil, w.Settings.AgentReferences)},
		},
	}
	var changed *RepoRulesChangedError
	if err := db.MoveRules(ctx, m); !errors.As(err, &changed) || changed.Repo != "fabrikam/app" || !strings.Contains(err.Error(), "Look at the new preview") {
		t.Fatalf("stale repository: %v", err)
	}
	if after, _, _ := db.SettingsRow(ctx, "fabrikam/web"); len(after.Settings.AgentReferences) != 1 {
		t.Error("fabrikam/web changed although the move was refused")
	}
	if list, _ := db.AuditFor(ctx, orgRef(appRepo), 10); len(list) != 0 {
		t.Errorf("the organization changed although the move was refused: %+v", list)
	}
	// The level changed since the preview: its version check refuses it.
	if _, err := db.Save(ctx, orgRef(appRepo), alice, []Change{{Setting: levels.References, Op: SetValue, Value: []agentrules.Reference{ref}}}); err != nil {
		t.Fatal(err)
	}
	m.Repos = m.Repos[1:]
	var conflict *ConflictError
	if err := db.MoveRules(ctx, m); !errors.As(err, &conflict) {
		t.Fatalf("stale level: %v", err)
	}
	if after, _, _ := db.SettingsRow(ctx, "fabrikam/web"); len(after.Settings.AgentReferences) != 1 {
		t.Error("fabrikam/web changed although the move was refused")
	}
	// A repository with no saved settings any more is a change too.
	m.Change = Change{}
	m.Repos = []RulesMoveRepo{{Name: "fabrikam/gone", Fingerprint: stale}}
	if err := db.MoveRules(ctx, m); !errors.As(err, &changed) {
		t.Fatalf("no saved settings: %v", err)
	}
}
