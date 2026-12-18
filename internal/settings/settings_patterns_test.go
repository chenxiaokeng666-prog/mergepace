package settings

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/mergerule"
)

// A saved row whose merge rule holds a file pattern Mergepace can't read
// (saved before such patterns were refused) is kept, not dropped back to
// looser settings: the rule lets nothing merge. New saves still refuse it,
// but other changes to the row still save (#1672).
func TestSavedUnreadablePattern(t *testing.T) {
	t.Parallel()
	brokenRules := func() *mergerule.Policy {
		return &mergerule.Policy{Rules: []mergerule.Rule{
			{Name: "Secrets", When: mergerule.Cond{Touches: []string{"secrets/[x"}}, Then: mergerule.Outcome{Kind: mergerule.People, People: 2}},
		}, Default: mergerule.Outcome{Kind: mergerule.AgentMerges}}
	}
	row := good("acme/app", time.Unix(1000, 0))
	row.Merge = brokenRules()
	if err := row.Validate(); err == nil || !strings.Contains(err.Error(), `"secrets/[x"`) {
		t.Fatalf("Validate = %v", err)
	}

	check := func(s *Store, how string) {
		t.Helper()
		st, ok := s.Get("acme/app")
		if !ok || st.Merge == nil {
			t.Fatalf("%s: the saved row was dropped", how)
		}
		d := st.Merge.Decide(mergerule.Facts{Files: []string{"web/app.ts"}, CI: mergerule.Passing, Approvals: 3})
		if d.Allowed || !strings.Contains(d.Why, "secrets/[x") {
			t.Fatalf("%s: decision %+v", how, d)
		}
	}

	s := &Store{Base: config.Default()}
	if n, _ := s.Restore([]Settings{row}); n != 1 {
		t.Fatalf("restored %d", n)
	}
	check(s, "Restore")

	a := &Store{Base: config.Default()}
	if !a.Adopt("acme/app", row, true) {
		t.Fatal("Adopt refused the row")
	}
	check(a, "Adopt")

	y := &Store{Base: config.Default()}
	if changed, _ := y.Sync(map[string]Settings{"acme/app": row}, nil); len(changed) != 1 {
		t.Fatalf("Sync changed %v", changed)
	}
	check(y, "Sync")

	// Other changes still save; the rule stays as it was.
	if _, _, err := s.Update("acme/app", func(st *Settings) { st.MaxAgents = 2 }); err != nil {
		t.Fatalf("Update of another setting: %v", err)
	}
	st, _ := s.Get("acme/app")
	if st.MaxAgents != 2 {
		t.Fatal("the change wasn't saved")
	}
	check(s, "Update")
	st.MaxAgents = 3
	if err := s.Set(st); err != nil {
		t.Fatalf("Set of another setting: %v", err)
	}
	check(s, "Set")

	// Changing the rules to another unreadable pattern is refused.
	_, _, err := s.Update("acme/app", func(st *Settings) {
		st.Merge = brokenRules()
		st.Merge.Rules[0].When.Touches = []string{`a\`}
	})
	if err == nil || !strings.Contains(err.Error(), "can't be read") {
		t.Fatalf("Update with a new unreadable pattern: %v", err)
	}
	st, _ = s.Get("acme/app")
	st.Merge = brokenRules()
	st.Merge.Rules[0].Name = "Other"
	if err := s.Set(st); err == nil {
		t.Fatal("Set of changed rules with an unreadable pattern was accepted")
	}

	// A fresh row with one is refused too.
	fresh := good("acme/new", time.Unix(1000, 0))
	fresh.Merge = brokenRules()
	if err := (&Store{Base: config.Default()}).Set(fresh); err == nil {
		t.Fatal("Set accepted an unreadable pattern")
	}
}

// Labels, focus labels, branch prefixes and instructions refuse invisible
// characters as well as control ones when saved (route.PlainText's rule,
// #1964); accents and emoji (with their joiner) still pass, and settings
// saved before the stricter check keep loading and saving.
func TestSaveRefusesInvisibleCharacters(t *testing.T) {
	t.Parallel()
	at := time.Unix(1000, 0)
	hidden := map[string]string{
		"hangul filler":    "\u3164",
		"braille blank":    "\u2800",
		"zero width space": "\u200b",
		"line separator":   "\u2028",
	}
	for name, h := range hidden {
		for _, c := range []struct {
			field  string
			change func(*Settings)
			want   string
		}{
			{"label", func(st *Settings) { st.Label = "rea" + h + "dy" }, "The task label has an invisible"},
			{"urgent label", func(st *Settings) { st.UrgentLabel = "urg" + h + "ent" }, "The urgent label has an invisible"},
			{"strong label", func(st *Settings) { st.StrongLabel = "str" + h + "ong" }, "The strong label has an invisible"},
			{"light label", func(st *Settings) { st.LightLabel = "li" + h + "ght" }, "The light label has an invisible"},
			{"question label", func(st *Settings) { st.QuestionLabel = "as" + h + "k" }, "The question label has an invisible"},
			{"focus", func(st *Settings) { st.Focus = []string{"bug", "fo" + h + "cus"} }, "The focus label"},
			{"branch prefix", func(st *Settings) { st.AgentBranchPrefixes = []string{"bot" + h + "/"} }, `The branch prefix "bot`},
			{"instructions", func(st *Settings) { st.Instructions = "Do this." + h + "Then that." }, "The instructions have an invisible"},
		} {
			s := &Store{Base: config.Default()}
			st := good("acme/app", at)
			c.change(&st)
			err := s.Set(st)
			if err == nil || !strings.Contains(err.Error(), c.want) || (c.field != "branch prefix" && !strings.Contains(err.Error(), "then save")) {
				t.Errorf("%s in the %s: Set gave %v, want an error saying %q and what to do", name, c.field, err, c.want)
			}
			if _, ok := s.Get("acme/app"); ok {
				t.Errorf("%s in the %s: saved anyway", name, c.field)
			}
			s.Set(good("acme/app", at))
			if _, _, err := s.Update("acme/app", c.change); err == nil {
				t.Errorf("%s in the %s: Update saved it", name, c.field)
			}
		}
	}

	s := &Store{Base: config.Default()}
	ok := good("acme/app", at)
	ok.Label, ok.Focus = "prêt 🚀", []string{"déjà-vu", "👩\u200d💻"}
	ok.Instructions = "Line one\n\tLine two, é, 👩\u200d💻"
	ok.AgentBranchPrefixes = []string{"café/"}
	if err := s.Set(ok); err != nil {
		t.Fatalf("accents and emoji: %v", err)
	}

	// Saved before the stricter check: it still loads, other changes still
	// save, and only a new value is checked.
	old := good("acme/old", at)
	old.Label, old.Focus = "rea"+hidden["hangul filler"]+"dy", []string{"fo" + hidden["braille blank"] + "cus"}
	old.Instructions = "Do this." + hidden["hangul filler"]
	if err := old.validSaved(); err != nil {
		t.Fatalf("a row saved before the stricter check no longer reads: %v", err)
	}
	if n, _ := s.Restore(append(s.All(), old)); n != 1 {
		t.Fatalf("restored %d, want the old row", n)
	}
	if _, _, err := s.Update("acme/old", func(st *Settings) { st.MaxAgents = 6 }); err != nil {
		t.Fatalf("another change to old settings: %v", err)
	}
	if got, _ := s.Get("acme/old"); got.MaxAgents != 6 || got.Label != old.Label || !slices.Equal(got.Focus, old.Focus) {
		t.Fatalf("old settings after a change: %+v", got)
	}
	if _, _, err := s.Update("acme/old", func(st *Settings) { st.Label = "ne" + hidden["line separator"] + "w" }); err == nil {
		t.Fatal("a new label with a hidden character replaced the old one")
	}
	if _, _, err := s.Update("acme/old", func(st *Settings) { st.Label = "ready" }); err != nil {
		t.Fatalf("fixing the old label: %v", err)
	}
}

// A new repository at a replaced one's name has its text checked against
// its own settings (none), not the replaced repository's: a hidden
// character the old row kept isn't let in again (#1992).
func TestSaveChecksHiddenAgainstOwnRepository(t *testing.T) {
	t.Parallel()
	at := time.Unix(1000, 0)
	s := &Store{Base: config.Default()}
	old := withID(good("acme/app", at), "42")
	old.Label = "rea\u3164dy" // saved before the stricter check
	if n, _ := s.Restore([]Settings{old}); n != 1 {
		t.Fatalf("restored %d, want the old row", n)
	}
	// The same repository keeps its label on a save.
	same := withID(good("acme/app", at.Add(time.Minute)), "42")
	same.Label = old.Label
	if err := s.Set(same); err != nil {
		t.Fatalf("the repository's own saved label: %v", err)
	}
	// Another repository that took the name doesn't inherit it.
	replaced := withID(good("acme/app", at.Add(time.Hour)), "43")
	replaced.Label = old.Label
	if err := s.Set(replaced); err == nil || !strings.Contains(err.Error(), "The task label has an invisible") {
		t.Fatalf("new repository at the name saved the old one's hidden label: %v", err)
	}
	if got, _ := s.Get("acme/app"); got.RepoID != "42" {
		t.Fatalf("after the refused save: %+v", got)
	}
}

// clip drops every character plaintext hides, so a quoted value in a
// message can't hide or reorder text, and keeps accents and emoji.
func TestClipDropsHidden(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"bot\u200b/":            "bot/",
		"bot\u2028/":            "bot/",
		"b\u3164o\u2800t/":      "bot/",
		"a\u202eb\x00c":         "abc",
		"café 🚀":                "café 🚀",
		strings.Repeat("x", 45): strings.Repeat("x", 40) + "…",
	} {
		if got := clip(in); got != want {
			t.Errorf("clip(%q) = %q, want %q", in, got, want)
		}
	}
}
