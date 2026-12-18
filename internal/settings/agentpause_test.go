package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

func names(list []AgentPause) string {
	var out []string
	for _, p := range list {
		out = append(out, p.Name)
	}
	return strings.Join(out, " ")
}

// Agents are paused by stable name: a start ID and case don't count.
// Pausing twice changes nothing; resuming takes one off.
func TestPauseAgentByStableName(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	st := good("acme/app", at)
	if ch, err := st.PauseAgent(" Octo/Builder-A-s-7f3c ", "octo", at); !ch || err != nil {
		t.Fatalf("pause: %v %v", ch, err)
	}
	if ch, err := st.PauseAgent("octo/builder-a", "hubot", at.Add(time.Hour)); ch || err != nil {
		t.Fatalf("pausing again: %v %v", ch, err)
	}
	for agent, want := range map[string]bool{
		"octo/builder-a": true, "octo/builder-a-s-0123abcd": true, "OCTO/BUILDER-A": true,
		"octo/builder-b": false, "hubot/builder-a": false, "builder-a": false, "": false,
	} {
		if got := st.AgentPaused(agent) != nil; got != want {
			t.Fatalf("%q paused: %v, want %v", agent, got, want)
		}
	}
	if p := st.AgentPaused("octo/builder-a-s-7f3c"); p.By != "octo" || !p.Since.Equal(at) {
		t.Fatalf("pause %+v", p)
	}
	if _, err := st.PauseAgent("  ", "octo", at); err == nil {
		t.Fatal("an empty name was paused")
	}
	if _, err := st.PauseAgent(strings.Repeat("x", MaxPausedAgentName+1), "octo", at); err == nil {
		t.Fatal("a too long name was paused")
	}
	if st.ResumeAgent("octo/builder-b") != nil {
		t.Fatal("resumed an agent that isn't paused")
	}
	if p := st.ResumeAgent("octo/builder-a-s-9999"); p == nil || st.PausedAgents != nil {
		t.Fatalf("resume: %+v, left %+v", p, st.PausedAgents)
	}
}

// A person can pause at most MaxPausedAgents agents. A saved list over it
// (two copies each paused one at once) still passes Validate, so a merge
// never makes the row unreadable.
func TestPausedAgentsBound(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	st := good("acme/app", at)
	for i := range MaxPausedAgents {
		if _, err := st.PauseAgent(fmt.Sprintf("octo/b%d", i), "octo", at); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PauseAgent("octo/one-more", "octo", at); !errors.Is(err, ErrTooManyPausedAgents) {
		t.Fatalf("one more: %v", err)
	}
	st.PausedAgents = append(st.PausedAgents, AgentPause{Name: "octo/x"})
	if err := st.Validate(); err != nil {
		t.Fatalf("a merged list over the bound: %v", err)
	}
	if _, err := st.PauseAgent("octo/one-more", "octo", at); !errors.Is(err, ErrTooManyPausedAgents) {
		t.Fatalf("one more over the bound: %v", err)
	}
	if err := (Settings{PausedAgents: []AgentPause{{Name: ""}}}.withGood()).Validate(); err == nil {
		t.Fatal("an empty name passed")
	}
}

func (st Settings) withGood() Settings {
	g := good("acme/app", time.Time{})
	g.PausedAgents = st.PausedAgents
	return g
}

// Clean never drops a pause: names are made stable, a name listed twice is
// kept once.
func TestCleanPausedAgents(t *testing.T) {
	t.Parallel()

	st := good("acme/app", time.Time{})
	st.PausedAgents = []AgentPause{{Name: " Octo/B ", By: "octo\n"}, {Name: "octo/b", By: "hubot"}, {Name: "octo/c-s-7f3c"}}
	st = st.Clean()
	if names(st.PausedAgents) != "octo/b octo/c-s-7f3c" || st.PausedAgents[0].By != "octo" {
		t.Fatalf("cleaned %+v", st.PausedAgents)
	}
}

// A name that ends in something like a start ID before its real one keeps
// it: saving (Clean) never strips a second one, so the agent stays paused
// and no other agent is paused instead. Resuming by the listed name works.
func TestPauseAgentNameLikeStartID(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	st := good("acme/app", at)
	if ch, err := st.PauseAgent("octo/fix", "octo", at); !ch || err != nil {
		t.Fatalf("pause octo/fix: %v %v", ch, err)
	}
	st.ResumeAgent("octo/fix")
	if ch, err := st.PauseAgent("octo/fix-s-cafe-s-1234", "octo", at); !ch || err != nil {
		t.Fatalf("pause: %v %v", ch, err)
	}
	if names(st.PausedAgents) != "octo/fix-s-cafe" {
		t.Fatalf("saved %q", names(st.PausedAgents))
	}
	st = st.Clean()
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	for agent, want := range map[string]bool{
		"octo/fix-s-cafe-s-1234": true, "octo/fix-s-cafe-s-9999": true, "octo/fix": false,
	} {
		if got := st.AgentPaused(agent) != nil; got != want {
			t.Fatalf("after Clean, %q paused: %v, want %v (saved %q)", agent, got, want, names(st.PausedAgents))
		}
	}
	// With octo/fix paused too, pausing octo/fix-s-cafe still adds it.
	if ch, err := st.PauseAgent("octo/fix", "octo", at); !ch || err != nil {
		t.Fatalf("pause octo/fix: %v %v", ch, err)
	}
	st.ResumeAgent("octo/fix-s-cafe")
	if ch, err := st.PauseAgent("octo/fix-s-cafe-s-1234", "octo", at); !ch || err != nil {
		t.Fatalf("pause beside octo/fix: %v %v", ch, err)
	}
	if p := st.ResumeAgent("octo/fix-s-cafe"); p == nil || p.Name != "octo/fix-s-cafe" || names(st.PausedAgents) != "octo/fix" {
		t.Fatalf("resume by listed name: %+v, left %q", p, names(st.PausedAgents))
	}
}

// Set (a save of the Settings page) and Reset ("Use the server's
// settings") keep the paused agents; Set never adds one either.
func TestSetAndResetKeepPausedAgents(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	s := &Store{Base: config.Default()}
	if err := s.Set(good("acme/app", at)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.PauseAgent("octo/b", "octo", at) }); err != nil {
		t.Fatal(err)
	}
	edit := good("acme/app", at)
	edit.MaxAgents = 6
	if err := s.Set(edit); err != nil {
		t.Fatal(err)
	}
	if got := s.For("acme/app"); got.MaxAgents != 6 || names(got.PausedAgents) != "octo/b" {
		t.Fatalf("after Set: %+v", got)
	}
	sneaky := good("acme/web", at)
	sneaky.PausedAgents = []AgentPause{{Name: "octo/x"}}
	if err := s.Set(sneaky); err != nil {
		t.Fatal(err)
	}
	if got := s.For("acme/web"); got.PausedAgents != nil {
		t.Fatalf("Set added a pause: %+v", got.PausedAgents)
	}
	if err := s.Reset("acme/app", at); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Get("acme/app")
	if !ok || names(got.PausedAgents) != "octo/b" || got.MaxAgents != s.Base.Pace.MaxAgents {
		t.Fatalf("after Reset: %v %+v", ok, got)
	}
}

// While the repository's ID can't be read, pausing an agent is saved (it
// only makes things stricter); resuming one isn't.
func TestPauseAgentWhileIDUnknown(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	host := ids{"acme/app": "42"}
	s := &Store{Base: config.Default(), CurrentID: host.current}
	if err := s.Set(good("acme/app", at)); err != nil {
		t.Fatal(err)
	}
	delete(host, "acme/app")
	if _, after, err := s.Update("acme/app", func(st *Settings) { st.PauseAgent("octo/b", "octo", at) }); err != nil || names(after.PausedAgents) != "octo/b" {
		t.Fatalf("pause: %+v %v", after.PausedAgents, err)
	}
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.ResumeAgent("octo/b") }); !errors.Is(err, ErrRepoIDUnknown) {
		t.Fatalf("resume: %v, want ErrRepoIDUnknown", err)
	}
	// Pausing one and resuming another at once isn't only stricter.
	if _, _, err := s.Update("acme/app", func(st *Settings) {
		st.ResumeAgent("octo/b")
		st.PauseAgent("octo/c", "octo", at)
	}); !errors.Is(err, ErrRepoIDUnknown) {
		t.Fatalf("swap: %v, want ErrRepoIDUnknown", err)
	}
}

// Two server copies merge the paused agents per agent: an agent paused on
// either stays paused, and a resume made here stands even when the other
// copy changed the list too (#1345), unless that copy paused the same agent
// again since.
func TestRebasePausedAgents(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	saved := good("acme/app", at)
	saved.PausedAgents = []AgentPause{{Name: "octo/a", By: "octo", Since: at}}
	theirs := saved
	theirs.PausedAgents = append(saved.PausedAgents, AgentPause{Name: "octo/t", By: "octo", Since: at})

	var s Store
	s.Restore([]Settings{saved})
	s.Update("acme/app", func(st *Settings) {
		st.ResumeAgent("octo/a")
		st.PauseAgent("octo/m", "octo", at)
	})
	s.Rebase("acme/app", theirs, true)
	if got, _ := s.Get("acme/app"); names(got.PausedAgents) != "octo/t octo/m" {
		t.Fatalf("both changed: %q", names(got.PausedAgents))
	}

	// The other copy resumed octo/a and paused it again meanwhile: that
	// newer pause isn't the one resumed here, so it stays.
	var s3 Store
	s3.Restore([]Settings{saved})
	s3.Update("acme/app", func(st *Settings) { st.ResumeAgent("octo/a") })
	again := saved
	again.PausedAgents = []AgentPause{{Name: "octo/t", By: "octo", Since: at}, {Name: "octo/a", By: "hubot", Since: at.Add(time.Minute)}}
	s3.Rebase("acme/app", again, true)
	if got, _ := s3.Get("acme/app"); names(got.PausedAgents) != "octo/t octo/a" || got.AgentPaused("octo/a").By != "hubot" {
		t.Fatalf("paused again there: %+v", got.PausedAgents)
	}

	// #1349 review finding 1: this copy resumed octo/a and paused it again,
	// the other copy resumed it. The pause made here stays, also in the
	// pending safety a row this copy can't read gets.
	var s5 Store
	s5.Restore([]Settings{saved})
	s5.Update("acme/app", func(st *Settings) {
		st.ResumeAgent("octo/a")
		if _, err := st.PauseAgent("octo/a", "hubot", at.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	})
	if sf := s5.PendingSafety("acme/app"); names(sf.PausedAgents) != "octo/a" {
		t.Fatalf("pending re-pause here: %+v", sf.PausedAgents)
	}
	resumedThere := saved
	resumedThere.PausedAgents = []AgentPause{{Name: "octo/t", By: "octo", Since: at}}
	s5.Rebase("acme/app", resumedThere, true)
	if got, _ := s5.Get("acme/app"); names(got.PausedAgents) != "octo/t octo/a" || got.AgentPaused("octo/a").By != "hubot" {
		t.Fatalf("paused again here: %+v", got.PausedAgents)
	}

	// Both resumed the only paused agent: none is left.
	var s4 Store
	s4.Restore([]Settings{saved})
	s4.Update("acme/app", func(st *Settings) { st.ResumeAgent("octo/a") })
	none := saved
	none.PausedAgents, none.MaxAgents = nil, 6
	s4.Rebase("acme/app", none, true)
	if got, _ := s4.Get("acme/app"); got.PausedAgents != nil {
		t.Fatalf("both resumed: %+v", got.PausedAgents)
	}

	// Only this copy changed it: its resume stands.
	var s2 Store
	s2.Restore([]Settings{saved})
	s2.Update("acme/app", func(st *Settings) { st.ResumeAgent("octo/a") })
	other := saved
	other.MaxAgents = 6
	s2.Rebase("acme/app", other, true)
	if got, _ := s2.Get("acme/app"); got.PausedAgents != nil || got.MaxAgents != 6 {
		t.Fatalf("resume here, edit there: %+v", got)
	}
}

// #1329 review finding 1: with 199 paused, each copy pausing one more
// (and "Pause everything" here) merges to 201. That must not fail
// Validate, or Rebase would fall back to the other copy's row and drop
// both pauses made here. Patch, for a row this copy can't read whole, also
// keeps them.
func TestRebasePausedAgentsOverBound(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	saved := good("acme/app", at)
	for i := range MaxPausedAgents - 1 {
		saved.PausedAgents = append(saved.PausedAgents, AgentPause{Name: fmt.Sprintf("octo/b%d", i), By: "octo", Since: at})
	}
	theirs := saved
	theirs.PausedAgents = append(slices.Clone(saved.PausedAgents), AgentPause{Name: "octo/t", By: "octo", Since: at})
	theirs.UpdatedAt = at.Add(2 * time.Second)

	var s Store
	s.Restore([]Settings{saved})
	if _, _, err := s.Update("acme/app", func(st *Settings) {
		if _, err := st.PauseAgent("octo/m", "octo", at); err != nil {
			t.Fatal(err)
		}
		st.Paused = &Pause{By: "octo", Since: at}
		st.UpdatedAt = at.Add(time.Second)
	}); err != nil {
		t.Fatal(err)
	}
	sf := s.PendingSafety("acme/app")
	left, dropped := s.Rebase("acme/app", theirs, true)
	got, _ := s.Get("acme/app")
	if !left || got.Paused == nil || got.AgentPaused("octo/m") == nil || got.AgentPaused("octo/t") == nil || len(got.PausedAgents) != MaxPausedAgents+1 {
		t.Fatalf("merged=%v dropped=%v paused=%v n=%d", left, dropped, got.Paused, len(got.PausedAgents))
	}
	if err := got.Validate(); err != nil {
		t.Fatal(err)
	}

	row, err := json.Marshal(theirs)
	if err != nil {
		t.Fatal(err)
	}
	out, changed, err := sf.Patch(row, at)
	var patched Settings
	if err != nil || !changed || json.Unmarshal(out, &patched) != nil || len(patched.PausedAgents) != MaxPausedAgents+1 || patched.Validate() != nil {
		t.Fatalf("patched %v %v n=%d", changed, err, len(patched.PausedAgents))
	}
}

// PendingSafety names the agents paused here, and Patch adds them to a row
// this copy can't read as a whole, keeping what is there.
func TestPausedAgentsSafety(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	saved := good("acme/app", at)
	saved.PausedAgents = []AgentPause{{Name: "octo/a", By: "octo", Since: at}}
	var s Store
	s.Restore([]Settings{saved})
	s.Update("acme/app", func(st *Settings) {
		st.ResumeAgent("octo/a")
		st.PauseAgent("octo/m", "octo", at)
	})
	sf := s.PendingSafety("acme/app")
	if names(sf.PausedAgents) != "octo/m" || sf.Empty() {
		t.Fatalf("pending %+v", sf)
	}
	out, changed, err := sf.Patch([]byte(`{"repo":"acme/app","future":1,"paused_agents":[{"name":"octo/z"}]}`), at)
	var row struct {
		Future       int          `json:"future"`
		PausedAgents []AgentPause `json:"paused_agents"`
	}
	if err != nil || !changed || json.Unmarshal(out, &row) != nil || row.Future != 1 || names(row.PausedAgents) != "octo/z octo/m" {
		t.Fatalf("patched %v %v %s", changed, err, out)
	}
	if _, again, _ := sf.Patch(out, at); again {
		t.Fatal("patching twice changed the row again")
	}
	if out, changed, _ := sf.Patch([]byte(`{"repo":"acme/app"}`), at); !changed || !strings.Contains(string(out), `"octo/m"`) {
		t.Fatalf("no list on the row: %s", out)
	}
	unreadable := `{"repo":"acme/app","paused_agents":"??"}`
	if out, changed, _ := sf.Patch([]byte(unreadable), at); changed || string(out) != unreadable {
		t.Fatalf("unreadable list changed: %s", out)
	}
}

// A pause keeps the agent's key and launcher (#1335): the key is held for
// any name, the launcher is held until every pause holding it is resumed,
// an ID that can't be real isn't kept, and both survive a JSON round trip
// and a merge with another copy (the stricter way).
func TestPauseAgentKeyAndLauncher(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	var st Settings
	if ok, err := st.PauseAgentWith("octo/a-s-7f3c", "octo", at, " k1 ", "l-a"); !ok || err != nil {
		t.Fatalf("pause: %v %v", ok, err)
	}
	if p := st.KeyPaused("k1"); p == nil || p.Name != "octo/a" || p.Launcher != "l-a" {
		t.Fatalf("key k1: %+v", p)
	}
	if st.KeyPaused("") != nil || st.KeyPaused("k2") != nil {
		t.Fatal("an empty or other key is paused")
	}
	if !st.LauncherHeld("l-a") || st.LauncherHeld("") || st.LauncherHeld("l-b") {
		t.Fatal("launcher held wrong")
	}
	// Pausing again keeps the saved pause as it is.
	if ok, _ := st.PauseAgentWith("octo/a", "hubot", at, "k9", "l-z"); ok || st.PausedAgents[0].Key != "k1" {
		t.Fatalf("paused again: %+v", st.PausedAgents)
	}
	st.PauseAgentWith("octo/b", "octo", at, strings.Repeat("k", MaxPauseID+1), "l-\x01a")
	if p := st.AgentPaused("octo/b"); p == nil || p.Key != "" || p.Launcher != "" {
		t.Fatalf("IDs that can't be real: %+v", p)
	}
	st.PauseAgentWith("octo/c", "octo", at, "", "l-a")
	st.ResumeAgent("octo/a")
	if st.KeyPaused("k1") != nil || !st.LauncherHeld("l-a") {
		t.Fatal("after resuming octo/a: its key stays paused, or octo/c's launcher isn't held")
	}

	b, err := json.Marshal(st.PausedAgents)
	if err != nil {
		t.Fatal(err)
	}
	var back []AgentPause
	if err := json.Unmarshal(b, &back); err != nil || !slices.EqualFunc(back, st.PausedAgents, func(x, y AgentPause) bool {
		return x.Name == y.Name && x.Key == y.Key && x.Launcher == y.Launcher
	}) {
		t.Fatalf("round trip %s: %+v %v", b, back, err)
	}

	// Two copies: one pauses with a key, the other pauses another agent.
	saved := good("acme/app", at)
	theirs := saved
	theirs.PausedAgents = []AgentPause{{Name: "octo/t", By: "octo", Since: at, Launcher: "l-t"}}
	var s Store
	s.Restore([]Settings{saved})
	s.Update("acme/app", func(st *Settings) { st.PauseAgentWith("octo/m", "octo", at, "km", "l-m") })
	s.Rebase("acme/app", theirs, true)
	got, _ := s.Get("acme/app")
	if got.KeyPaused("km") == nil || !got.LauncherHeld("l-m") || !got.LauncherHeld("l-t") {
		t.Fatalf("merged %+v", got.PausedAgents)
	}
}

func TestHoldLauncher(t *testing.T) {
	t.Parallel()

	var st Settings
	now := time.Now()
	if st.HoldLauncher("b1", "l-a") {
		t.Fatal("held a launcher for an agent that isn't paused")
	}
	st.PauseAgent("b1-s-0123456789", "octo", now)
	before := st.PausedAgents
	if st.HoldLauncher("b1", "") || st.HoldLauncher("b1", "l\x00a") {
		t.Fatal("held an empty or unreadable launcher ID")
	}
	if !st.HoldLauncher("B1-s-aaaaaaaaaa", " l-a ") {
		t.Fatal("didn't hold the launcher")
	}
	if p := st.AgentPaused("b1"); p == nil || p.Launcher != "l-a" || !st.LauncherHeld("l-a") {
		t.Fatalf("pause %+v", p)
	}
	if before[0].Launcher != "" {
		t.Fatal("changed the list it was given, not a copy")
	}
	// A pause that holds a launcher keeps it.
	if st.HoldLauncher("b1", "l-b") || st.AgentPaused("b1").Launcher != "l-a" {
		t.Fatalf("pause %+v", st.AgentPaused("b1"))
	}
}

// #1493 item 1: a launcher put on a pause here (HoldLauncher), or a key
// (FillPauseKey), survives the merge with another copy's change of that
// same pause, so Resume still finds the launcher it has to resume, and the
// key stays held.
func TestRebaseKeepsHeldLauncherAndKey(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	saved := good("acme/app", at)
	saved.PausedAgents = []AgentPause{{Name: "octo/a", By: "octo", Since: at}}

	// Here: octo/a's pause gets launcher l-a and key k1. There: another
	// agent is paused (the list changed, octo/a's entry as it was).
	var s Store
	s.Restore([]Settings{saved})
	s.Update("acme/app", func(st *Settings) {
		if !st.HoldLauncher("octo/a", "l-a") || !st.FillPauseKey("octo/a", "k1") {
			t.Fatal("nothing held")
		}
	})
	if sf := s.PendingSafety("acme/app"); len(sf.PausedAgents) != 1 || sf.PausedAgents[0].Launcher != "l-a" {
		t.Fatalf("pending: %+v", sf.PausedAgents)
	}
	theirs := saved
	theirs.PausedAgents = append(slices.Clone(saved.PausedAgents), AgentPause{Name: "octo/t", By: "octo", Since: at})
	s.Rebase("acme/app", theirs, true)
	got, _ := s.Get("acme/app")
	if p := got.AgentPaused("octo/a"); p == nil || p.Launcher != "l-a" || p.Key != "k1" || got.AgentPaused("octo/t") == nil {
		t.Fatalf("merged %+v", got.PausedAgents)
	}

	// The union keeps theirs' entry and fills in only what it lacks: a
	// launcher or key theirs has is never replaced.
	mine := []AgentPause{{Name: "octo/a", Launcher: "l-m", Key: "km"}, {Name: "octo/b", Launcher: "l-b"}}
	their := []AgentPause{{Name: "octo/a", By: "hubot", Launcher: "l-t"}}
	out := unionAgentPauses(their, mine)
	if len(out) != 2 || out[0].By != "hubot" || out[0].Launcher != "l-t" || out[0].Key != "km" || out[1].Launcher != "l-b" {
		t.Fatalf("union %+v", out)
	}
	if their[0].Key != "" {
		t.Fatal("changed theirs, not a copy")
	}
}

// #1493 item 7: a pause saved without a key gets the agent's key once,
// never a second one.
func TestFillPauseKey(t *testing.T) {
	t.Parallel()

	var st Settings
	if st.FillPauseKey("b1", "k1") {
		t.Fatal("filled a key for an agent that isn't paused")
	}
	st.PauseAgent("b1", "octo", time.Now())
	before := st.PausedAgents
	if st.FillPauseKey("b1", "") || st.FillPauseKey("b1", "k\x00") {
		t.Fatal("filled an empty or unreadable key")
	}
	if !st.FillPauseKey("b1-s-0123456789", " k1 ") || st.KeyPaused("k1") == nil || before[0].Key != "" {
		t.Fatalf("pause %+v, given list %+v", st.PausedAgents, before)
	}
	if st.FillPauseKey("b1", "k2") || st.AgentPaused("b1").Key != "k1" {
		t.Fatalf("replaced the key: %+v", st.AgentPaused("b1"))
	}
	if p := st.LauncherHolder("l-x"); p != nil {
		t.Fatalf("holder %+v", p)
	}
	st.HoldLauncher("b1", "l-x")
	if p := st.LauncherHolder("l-x"); p == nil || p.Name != "b1" || st.LauncherHolder("") != nil {
		t.Fatalf("holder %+v", p)
	}
}

// #1585 item 1: Patch keeps the fields of a pause entry this copy doesn't
// know (a newer copy's): an entry it leaves alone is kept as it is, one it
// fills a key or launcher into keeps its other fields, and an entry that
// needs filling in but isn't an object leaves the row's list as it was.
func TestPatchKeepsUnknownPauseFields(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	since := at.Format(time.RFC3339)
	sf := Safety{PausedAgents: []AgentPause{
		{Name: "octo/a", By: "octo", Since: at, Key: "k-a", Launcher: "l-a"},
		{Name: "octo/m", By: "octo", Since: at},
	}}
	row := `{"repo":"acme/app","paused_agents":[` +
		`{"name":"octo/a","by":"octo","since":"` + since + `","why":"too fast"},` +
		`{"name":"octo/z","by":"octo","since":"` + since + `","until":{"at":"later"}}]}`
	out, changed, err := sf.Patch([]byte(row), at)
	if err != nil || !changed {
		t.Fatalf("patched %v %v", changed, err)
	}
	var got struct {
		PausedAgents []map[string]any `json:"paused_agents"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.PausedAgents) != 3 {
		t.Fatalf("entries %s", out)
	}
	a, z, m := got.PausedAgents[0], got.PausedAgents[1], got.PausedAgents[2]
	if a["name"] != "octo/a" || a["why"] != "too fast" || a["key"] != "k-a" || a["launcher"] != "l-a" {
		t.Errorf("filled-in entry lost a field or wasn't filled: %v", a)
	}
	if z["name"] != "octo/z" || fmt.Sprint(z["until"]) != "map[at:later]" {
		t.Errorf("untouched entry changed: %v", z)
	}
	if m["name"] != "octo/m" {
		t.Errorf("added entry: %v", m)
	}
	if _, again, _ := sf.Patch(out, at); again {
		t.Error("patching twice changed the row again")
	}
	// Still read the same by this copy: nothing gets looser.
	var mine struct {
		PausedAgents []AgentPause `json:"paused_agents"`
	}
	if err := json.Unmarshal(out, &mine); err != nil || names(mine.PausedAgents) != "octo/a octo/z octo/m" {
		t.Fatalf("read back %v %v", mine.PausedAgents, err)
	}

	// An entry that isn't an object (null reads as an empty pause) is kept
	// as it is, and this copy's pause is still added (#1619).
	odd := `{"repo":"acme/app","paused_agents":[null]}`
	zero := Safety{PausedAgents: []AgentPause{{Key: "k-x"}}}
	if out, changed, err := zero.Patch([]byte(odd), at); err != nil || !changed || !strings.HasPrefix(string(out), `{"paused_agents":[null,{`) || !strings.Contains(string(out), `"key":"k-x"`) {
		t.Errorf("odd entry: %v %v %s", changed, err, out)
	}
}
