package settings

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

// ids answers Store.CurrentID: the repositories at each name now (a
// missing name: not readable).
type ids map[string]string

func (m ids) current(_ context.Context, repo string) (string, string) {
	if id, ok := m[strings.ToLower(repo)]; ok {
		return "github.com", id
	}
	return "", ""
}

// Set and Update record the repository's current ID, and refuse to save
// while it can't be read.
func TestSetAndUpdateRecordTheID(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	host := ids{"acme/app": "42"}
	s := &Store{Base: config.Default(), CurrentID: host.current}
	if err := s.Set(good("acme/app", now)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get("acme/app"); got.Host != "github.com" || got.RepoID != "42" {
		t.Fatalf("Set: %+v; want the ID recorded", got)
	}
	if _, after, err := s.Update("acme/app", func(st *Settings) { st.MaxAgents = 6 }); err != nil || after.RepoID != "42" {
		t.Fatalf("Update: %+v, %v", after, err)
	}
	if err := s.Set(good("acme/unknown", now)); !errors.Is(err, ErrRepoIDUnknown) {
		t.Fatalf("Set, ID unknown: %v, want ErrRepoIDUnknown", err)
	}
	if _, _, err := s.Update("acme/unknown", func(st *Settings) { st.MaxAgents = 6 }); !errors.Is(err, ErrRepoIDUnknown) {
		t.Fatalf("Update, ID unknown: %v, want ErrRepoIDUnknown", err)
	}
	if _, ok := s.Get("acme/unknown"); ok {
		t.Fatal("settings saved while the ID was unknown")
	}

	// Another repository takes the name: Update starts from the defaults,
	// not from the old repository's settings, and records the new ID.
	host["acme/app"] = "43"
	before, after, err := s.Update("acme/app", func(st *Settings) { st.MinAgents = 2 })
	if err != nil {
		t.Fatal(err)
	}
	if before.MaxAgents == 6 || after.MaxAgents == 6 || after.RepoID != "43" {
		t.Fatalf("replaced: before %+v, after %+v; want the defaults and ID 43", before, after)
	}

	// A rename (same ID, new name): Update starts from its own settings.
	host["acme/renamed"] = "43"
	if before, _, err := s.Update("acme/renamed", func(st *Settings) { st.MinAgents = 3 }); err != nil || before.MinAgents != 2 {
		t.Fatalf("renamed: before %+v, %v; want its own settings", before, err)
	}
	if _, ok := s.Get("acme/app"); ok {
		t.Fatal("the renamed repository's settings stayed under its old name")
	}
}

// FillIDsFrom gives settings in memory the IDs the database filled in,
// once: settings marked gone are never filled in later.
func TestFillIDsFrom(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	s := &Store{Base: config.Default()}
	s.Restore([]Settings{good("acme/app", now), good("acme/gone", now)})
	saved := []Settings{good("acme/app", now), good("acme/gone", now)}
	saved[0].Host, saved[0].RepoID = "github.com", "42"
	saved[1].Host, saved[1].RepoID = "github.com", RepoIDGone
	v := s.Version()
	if n := s.FillIDsFrom(saved); n != 2 || s.Version() == v {
		t.Fatalf("FillIDsFrom changed %d, want 2", n)
	}
	if got, err := s.Checked("acme/app", "github.com", "42"); err != nil || got.RepoID != "42" {
		t.Fatalf("filled in: %+v, %v", got, err)
	}
	saved[1].RepoID = "77" // a repository took the name since
	if n := s.FillIDsFrom(saved); n != 0 {
		t.Fatalf("FillIDsFrom again changed %d, want 0", n)
	}
	if _, err := s.Checked("acme/gone", "github.com", "77"); !errors.Is(err, ErrReplaced) {
		t.Fatalf("gone settings, new repository at the name: %v, want ErrReplaced", err)
	}
}

// While the ID can't be read, Update saves only changes that make things
// stricter (pausing starts or everything, recording a stop after a bad
// merge); a resume or any other change is refused.
func TestUpdateWhileIDUnknownOnlyStricter(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	host := ids{"acme/app": "42"}
	s := &Store{Base: config.Default(), CurrentID: host.current}
	if err := s.Set(good("acme/app", now)); err != nil {
		t.Fatal(err)
	}
	delete(host, "acme/app") // the code host can't be reached

	if _, _, err := s.Update("acme/app", func(st *Settings) { st.MaxAgents = 6 }); !errors.Is(err, ErrRepoIDUnknown) {
		t.Fatalf("other change: %v, want ErrRepoIDUnknown", err)
	}
	_, after, err := s.Update("acme/app", func(st *Settings) { st.StartsPaused = true })
	if err != nil || !after.StartsPaused || after.RepoID != "42" {
		t.Fatalf("pause starts: %+v, %v; want saved, keeping ID 42", after, err)
	}
	pause := &Pause{By: "octo", Since: now}
	if _, after, err = s.Update("acme/app", func(st *Settings) { st.Paused = pause }); err != nil || after.Paused == nil {
		t.Fatalf("pause everything: %+v, %v; want saved", after, err)
	}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.Paused = &Pause{By: "octo", Since: now, Until: now.Add(time.Minute)} }); !errors.Is(err, ErrRepoIDUnknown) {
		t.Fatalf("pause changed (could end sooner): %v, want ErrRepoIDUnknown", err)
	}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.Paused = nil }); !errors.Is(err, ErrRepoIDUnknown) {
		t.Fatalf("resume everything: %v, want ErrRepoIDUnknown", err)
	}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.StartsPaused = false }); !errors.Is(err, ErrRepoIDUnknown) {
		t.Fatalf("resume starts: %v, want ErrRepoIDUnknown", err)
	}
	if _, after, err = s.Update("acme/app", func(st *Settings) { st.MergeStop = &MergeStop{PR: 7, Since: now} }); err != nil || after.MergeStop == nil {
		t.Fatalf("record a stop: %+v, %v; want saved", after, err)
	}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.MergeStop = nil }); !errors.Is(err, ErrRepoIDUnknown) {
		t.Fatalf("end a stop: %v, want ErrRepoIDUnknown", err)
	}
	got, _ := s.Get("acme/app")
	if !got.StartsPaused || got.Paused == nil || got.MergeStop == nil || got.MaxAgents == 6 || got.RepoID != "42" {
		t.Fatalf("saved: %+v", got)
	}
}

// Set and ResetKeeping use only the repository's own settings: those
// saved under the name for a repository that had it before give it no
// pause, and aren't handed to keep (#1136).
func TestSetAndResetIgnoreAReplacedRepository(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	host := ids{"acme/app": "42"}
	s := &Store{Base: config.Default(), CurrentID: host.current}
	if err := s.Set(good("acme/app", now)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.StartsPaused, st.MaxAgents = true, 6 }); err != nil {
		t.Fatal(err)
	}
	host["acme/app"] = "43" // another repository took the name
	called := false
	if err := s.ResetKeeping("acme/app", now, func(old Settings) (Settings, bool) { called = true; return old, true }); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("ResetKeeping handed the replaced repository's settings to keep")
	}
	if err := s.Set(good("acme/app", now)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get("acme/app"); got.StartsPaused || got.RepoID != "43" {
		t.Fatalf("Set: %+v; want no pause carried over, ID 43", got)
	}

	// A rename (same ID, new name): ResetKeeping finds its own settings
	// under the old name and clears them.
	host["acme/renamed"] = "43"
	if err := s.ResetKeeping("acme/renamed", now, func(old Settings) (Settings, bool) { return Settings{}, false }); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get("acme/app"); ok {
		t.Fatal("the renamed repository's settings stayed after a reset")
	}
	delete(host, "acme/renamed")
	if err := s.ResetKeeping("acme/renamed", now, func(Settings) (Settings, bool) { return Settings{}, false }); !errors.Is(err, ErrRepoIDUnknown) {
		t.Fatalf("reset, ID unknown: %v, want ErrRepoIDUnknown", err)
	}
}

// A reset made before the saved copy is read (nothing in memory yet) is
// noted under the repository's name, so Restore doesn't bring older saved
// settings back.
func TestResetKeepingBeforeRestoreWithCurrentID(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	host := ids{"acme/app": "42"}
	s := &Store{Base: config.Default(), CurrentID: host.current}
	if err := s.Reset("acme/app", now); err != nil {
		t.Fatal(err)
	}
	old := good("acme/app", now.Add(-time.Hour))
	old.StartsPaused, old.Host, old.RepoID = true, "github.com", "42"
	if _, differs := s.Restore([]Settings{old}); !differs {
		t.Fatal("Restore: differs false; the database should drop the reset row")
	}
	if got, ok := s.Get("acme/app"); ok {
		t.Fatalf("Restore brought back settings reset since: %+v", got)
	}
}

// #1448 with IDs: settings left under the name by another repository
// aren't the new one's, so it starts on Small; its own saved settings,
// found by ID after a rename, are kept; an ID that can't be read saves
// nothing.
func TestStartNewByID(t *testing.T) {
	now := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	host := ids{"acme/app": "42"}
	s := &Store{Base: config.Default(), CurrentID: host.current}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.MaxAgents = 6 }); err != nil {
		t.Fatal(err)
	}
	host["acme/app"] = "43" // another repository took the name
	if done, err := s.StartNew("acme/app", "Mergepace (new repository)", now); err != nil || !done {
		t.Fatalf("StartNew = %v, %v", done, err)
	}
	if got, _ := s.Get("acme/app"); got.RepoID != "43" || got.MaxAgents != 2 || got.DailyStarts != 10 {
		t.Fatalf("saved %+v; want Small for ID 43", got)
	}
	if done, err := s.StartNew("acme/unknown", "Mergepace (new repository)", now); err == nil || done {
		t.Errorf("ID unknown: %v, %v; want an error and nothing saved", done, err)
	}
	if _, ok := s.Get("acme/unknown"); ok {
		t.Error("settings saved while the ID was unknown")
	}
}
