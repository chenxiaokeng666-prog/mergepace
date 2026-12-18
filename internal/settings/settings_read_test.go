package settings

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

// fakeRows is a database of settings rows shared by two server copies'
// stores (as the persister writes and reads them), for #1520.
type fakeRows struct {
	mu   sync.Mutex
	rows map[string]savedRow
}

// copyOn makes a store for one server copy on db: its changes are written
// at once (Write) and Fresh reads db's row.
func (db *fakeRows) copyOn(base config.Config) *Store {
	s := &Store{Base: base}
	s.Write = func() {
		db.mu.Lock()
		defer db.mu.Unlock()
		for _, c := range s.Unwritten() {
			db.rows[c.Key] = savedRow{c.Settings, c.Saved}
			s.Written(c)
		}
	}
	s.Fresh = func(repo string) {
		db.mu.Lock()
		row := db.rows[key(repo)]
		db.mu.Unlock()
		s.Adopt(repo, row.st, row.ok)
	}
	return s
}

// A save on one server copy shows on the next page another copy serves
// (ReadFresh), pauses included (#1520).
func TestReadFreshShowsAnotherCopysSave(t *testing.T) {
	t.Parallel()
	base := config.Default()
	db := &fakeRows{rows: map[string]savedRow{}}
	one, two := db.copyOn(base), db.copyOn(base)
	at := time.Date(2026, 11, 11, 16, 2, 0, 0, time.UTC)
	if got := two.For("acme/app").DailyStarts; got != 24 {
		t.Fatalf("before: %d", got)
	}
	if _, _, err := one.Update("acme/app", func(st *Settings) { st.DailyStarts, st.UpdatedAt = 48, at }); err != nil {
		t.Fatal(err)
	}
	if len(one.Unwritten()) != 0 {
		t.Fatalf("the save wasn't written at once: %+v", one.Unwritten())
	}
	two.ReadFresh("Acme/App")
	if got := two.For("acme/app").DailyStarts; got != 48 {
		t.Fatalf("the other copy's next page: %d, want 48", got)
	}
	if _, _, err := one.Update("acme/app", func(st *Settings) { st.Paused = &Pause{By: "octo", Since: at} }); err != nil {
		t.Fatal(err)
	}
	two.ReadFresh("acme/app")
	if two.For("acme/app").PausedAt(at.Add(time.Minute)) == nil {
		t.Fatal("the other copy's next page doesn't show the pause")
	}
}

// ReadFresh never makes a copy looser than what it saved itself and hasn't
// written yet: an older row without its pause is not taken (#1520).
func TestReadFreshKeepsUnwrittenPause(t *testing.T) {
	t.Parallel()
	base := config.Default()
	db := &fakeRows{rows: map[string]savedRow{}}
	s := db.copyOn(base)
	s.Write = nil // the write failed: the change waits for the next flush
	at := time.Date(2026, 11, 11, 16, 2, 0, 0, time.UTC)
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.Paused = &Pause{By: "octo", Since: at} }); err != nil {
		t.Fatal(err)
	}
	s.ReadFresh("acme/app")
	if s.For("acme/app").PausedAt(at.Add(time.Minute)) == nil {
		t.Fatal("ReadFresh dropped a pause not written yet")
	}
}

// #1554: a launcher or key filled into a pause entry the row already has
// is written to a row this copy can't read as a whole, even though the
// list keeps its length; the row's own key and launcher are never
// replaced, and a row that already holds it all isn't written again.
func TestSafetyPatchFillsPauseEntry(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 12, 3, 0, 0, 0, time.UTC)
	sf := Safety{PausedAgents: []AgentPause{{Name: "octo/a", By: "octo", Since: at, Key: "k1", Launcher: "l1"}}}
	since := at.Format(time.RFC3339)
	read := func(t *testing.T, out []byte) AgentPause {
		t.Helper()
		var row struct {
			Future       int          `json:"future"`
			PausedAgents []AgentPause `json:"paused_agents"`
		}
		if err := json.Unmarshal(out, &row); err != nil || row.Future != 1 || len(row.PausedAgents) != 1 {
			t.Fatalf("patched row %s (err %v)", out, err)
		}
		return row.PausedAgents[0]
	}
	for _, tc := range []struct {
		name, row     string
		key, launcher string
	}{
		{"launcher filled", `{"name":"octo/a","by":"octo","since":"` + since + `","key":"k1"}`, "k1", "l1"},
		{"key filled", `{"name":"octo/a","by":"octo","since":"` + since + `","launcher":"l1"}`, "k1", "l1"},
		{"both filled", `{"name":"octo/a","by":"other","since":"` + since + `"}`, "k1", "l1"},
		{"row's own kept", `{"name":"octo/a","by":"other","since":"` + since + `","key":"k0"}`, "k0", "l1"},
	} {
		raw := `{"repo":"acme/app","future":1,"paused_agents":[` + tc.row + `]}`
		out, changed, err := sf.Patch([]byte(raw), at)
		if err != nil || !changed {
			t.Fatalf("%s: changed %v, err %v", tc.name, changed, err)
		}
		if got := read(t, out); got.Key != tc.key || got.Launcher != tc.launcher || got.Name != "octo/a" {
			t.Fatalf("%s: entry %+v, want key %q launcher %q", tc.name, got, tc.key, tc.launcher)
		}
		if _, again, _ := sf.Patch(out, at); again {
			t.Fatalf("%s: patching twice changed the row again", tc.name)
		}
	}
	// The row already holds the same entry, or a fuller one: nothing to write.
	for _, row := range []string{
		`{"name":"octo/a","by":"octo","since":"` + since + `","key":"k1","launcher":"l1"}`,
		`{"name":"octo/a","by":"other","since":"` + since + `","key":"k0","launcher":"l0"}`,
	} {
		raw := `{"repo":"acme/app","future":1,"paused_agents":[` + row + `]}`
		if out, changed, err := sf.Patch([]byte(raw), at); err != nil || changed || string(out) != raw {
			t.Fatalf("%s: changed %v, err %v: %s", row, changed, err, out)
		}
	}
}

// #1619: an entry of the row this copy can't read is kept as it is, and a
// pause added in the same save is still written, with the readable
// entries patched as usual.
func TestSafetyPatchKeepsUnreadablePauseEntry(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 12, 3, 0, 0, 0, time.UTC)
	since := at.Format(time.RFC3339)
	sf := Safety{PausedAgents: []AgentPause{
		{Name: "octo/b", By: "octo", Since: at, Key: "k2"},
		{Name: "octo/new", By: "octo", Since: at},
	}}
	for _, odd := range []string{`"octo/a"`, `null`, `7`, `{"name":"octo/a","since":"later"}`} {
		row := `[` + odd + `,{"name":"octo/b","by":"octo","since":"` + since + `","future":true}]`
		raw := `{"repo":"acme/app","paused_agents":` + row + `}`
		out, changed, err := sf.Patch([]byte(raw), at)
		if err != nil || !changed {
			t.Fatalf("%s: changed %v, err %v", odd, changed, err)
		}
		var got struct {
			PausedAgents []json.RawMessage `json:"paused_agents"`
		}
		if err := json.Unmarshal(out, &got); err != nil || len(got.PausedAgents) != 3 {
			t.Fatalf("%s: patched row %s (err %v)", odd, out, err)
		}
		if string(got.PausedAgents[0]) != odd {
			t.Fatalf("%s: unreadable entry became %s", odd, got.PausedAgents[0])
		}
		var b map[string]any
		if err := json.Unmarshal(got.PausedAgents[1], &b); err != nil || b["key"] != "k2" || b["future"] != true {
			t.Fatalf("%s: readable entry not patched in place: %s", odd, got.PausedAgents[1])
		}
		var added AgentPause
		if err := json.Unmarshal(got.PausedAgents[2], &added); err != nil || added.Name != "octo/new" {
			t.Fatalf("%s: new pause not added: %s", odd, got.PausedAgents[2])
		}
		if _, again, _ := sf.Patch(out, at); again {
			t.Fatalf("%s: patching twice changed the row again", odd)
		}
	}
}
