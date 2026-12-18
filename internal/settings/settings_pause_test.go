package settings

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/config"
)

// Reviewers at once: 0 (not saved) is the default 2; 1 to 50 are kept; a
// value outside the limits (a hand-edited database) is the default too, not
// the nearest limit (fail closed).
func TestReviewers(t *testing.T) {
	for in, want := range map[int]int{0: DefaultReviewParallel, 1: 1, 3: 3, 9: 9, 50: 50, 51: DefaultReviewParallel, 99: DefaultReviewParallel, -2: DefaultReviewParallel} {
		if got := (Settings{ReviewParallel: in}).Reviewers(); got != want {
			t.Errorf("Reviewers with %d = %d, want %d", in, got, want)
		}
	}
	if DefaultReviewParallel != 2 {
		t.Errorf("the default is %d, want 2 (the design's)", DefaultReviewParallel)
	}
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	for _, n := range []int{0, MinReviewParallel, MaxReviewParallel} {
		st := good("acme/app", now)
		st.ReviewParallel = n
		if err := st.Validate(); err != nil {
			t.Errorf("Reviewers at once %d refused: %v", n, err)
		}
	}
}

func TestQuestionLabel(t *testing.T) {
	base := config.Default()
	if st := From("acme/app", base); st.QuestionLabel != "needs-answer" {
		t.Fatalf("default question label = %q", st.QuestionLabel)
	}
	// Saved before there was a question label: the server's stays in force.
	old := good("acme/app", time.Unix(1000, 0))
	if err := old.Validate(); err != nil {
		t.Fatalf("settings without a question label refused: %v", err)
	}
	if c := old.Apply(base); c.Tasks.QuestionLabel != "needs-answer" {
		t.Fatalf("question label = %q, want the server's", c.Tasks.QuestionLabel)
	}
	server := base
	server.Tasks.QuestionLabel = "asked"
	if c := old.Apply(server); c.Tasks.QuestionLabel != "asked" {
		t.Fatalf("question label = %q, want the server's asked", c.Tasks.QuestionLabel)
	}
	// A saved value Mergepace can't read counts as needs-answer, never none.
	for _, bad := range []string{"a,b", strings.Repeat("q", MaxLabel+1), "bad\x00label"} {
		st := good("acme/app", time.Unix(1000, 0))
		st.QuestionLabel = bad
		if c := st.Apply(server); c.Tasks.QuestionLabel != "needs-answer" {
			t.Errorf("unreadable %q: question label = %q, want needs-answer", bad, c.Tasks.QuestionLabel)
		}
	}
	s := &Store{Base: base}
	st := good("acme/app", time.Unix(1000, 0))
	st.QuestionLabel = "  on-hold "
	if err := s.Set(st); err != nil {
		t.Fatal(err)
	}
	if c := s.Config("acme/app"); c.Tasks.QuestionLabel != "on-hold" {
		t.Fatalf("question label = %q, want on-hold", c.Tasks.QuestionLabel)
	}
	for _, c := range []struct{ question, want string }{
		{"a,b", "question label must be 1 to 50"},
		{strings.Repeat("x", MaxLabel+1), "question label must be 1 to 50"},
		{"Ready", "question label must differ"},
		{"urgent", "question label must differ"},
		{"big", "question label must differ"},
		{"SMALL", "question label must differ"},
	} {
		st := good("acme/app", time.Unix(1000, 0))
		st.Label, st.UrgentLabel, st.StrongLabel, st.LightLabel = "ready", "urgent", "big", "small"
		st.QuestionLabel = c.question
		if err := st.Clean().Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: err = %v, want %q", c.question, err, c.want)
		}
	}
}

func TestQuestionLabelAgainstTheServers(t *testing.T) {
	s := &Store{Base: config.Default()}
	st := good("acme/app", time.Unix(1000, 0))
	st.QuestionLabel = "agent-strong" // strong left blank: the server's agent-strong
	if err := s.Set(st); err == nil || !strings.Contains(err.Error(), "question label must differ") {
		t.Fatalf("question named like the server's strong: %v", err)
	}
	st = good("acme/app", time.Unix(1000, 0))
	st.Label = "needs-answer" // question left blank: the server's needs-answer
	if err := s.Set(st); err == nil || !strings.Contains(err.Error(), "question label must differ") {
		t.Fatalf("task label named like the server's question label: %v", err)
	}
}

// NoFocus turns off a focus order the server sets; Clean drops the labels
// saved with it.
func TestNoFocusTurnsOffTheServers(t *testing.T) {
	base := config.Default()
	base.Tasks.Focus = []string{"security"}
	st := From("acme/app", base)
	if got := st.Apply(base).Tasks.Focus; !reflect.DeepEqual(got, []string{"security"}) {
		t.Fatalf("nothing saved: focus %v, want the server's", got)
	}
	st.NoFocus, st.Focus = true, []string{"docs"}
	if got := st.Apply(base).Tasks.Focus; len(got) != 0 {
		t.Fatalf("no focus: focus %v, want none", got)
	}
	if c := st.Clean(); len(c.Focus) != 0 || !c.NoFocus {
		t.Fatalf("Clean kept %v", c.Focus)
	}
	st.NoFocus = false
	if got := st.Apply(base).Tasks.Focus; !reflect.DeepEqual(got, []string{"docs"}) {
		t.Fatalf("own focus: %v", got)
	}
}

// A pause of everything (#724) is on until its "until"; a saved one that
// can't be read is kept, read the stricter way, never dropped.
func TestPauseOnAndClean(t *testing.T) {
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	var none *Pause
	if none.On(now) || none.Ended(now) {
		t.Fatal("a nil pause is on")
	}
	p := &Pause{By: "octo", Since: now.Add(-time.Hour), Until: now.Add(time.Hour)}
	if !p.On(now) || p.Ended(now) || p.On(now.Add(time.Hour)) || !p.Ended(now.Add(time.Hour)) {
		t.Fatal("until isn't followed")
	}
	if (&Pause{Since: now}).Ended(now.Add(1000 * time.Hour)) {
		t.Fatal("a pause without until ended by itself")
	}
	bad := &Pause{By: "oc\x00to" + strings.Repeat("é", 200), Since: now, Until: now.Add(-time.Minute)}
	c := bad.clean()
	if len(c.By) > MaxPauseBy || strings.ContainsRune(c.By, 0) || !c.Until.IsZero() || !utf8.ValidString(c.By) {
		t.Fatalf("cleaned %+v", c)
	}
	st := From("acme/app", config.Default())
	st.Paused = bad
	if err := st.Clean().Validate(); err != nil {
		t.Fatalf("a saved pause made the row invalid: %v", err)
	}
	s := &Store{Base: config.Default()}
	if n, _ := s.Restore([]Settings{st}); n != 1 || s.For("acme/app").PausedAt(now.Add(1000*time.Hour)) == nil {
		t.Fatal("a restored pause was lost or read the looser way")
	}
}

// Pausing everything skips the check against the server's settings, as
// pausing starts does; resuming doesn't.
func TestOnlyPausesEverything(t *testing.T) {
	now := time.Now()
	before := From("acme/app", config.Default())
	after := before
	after.Paused = &Pause{By: "octo", Since: now}
	if !onlyPauses(before, after) {
		t.Fatal("a pause isn't only a pause")
	}
	changed := after
	changed.Paused = &Pause{By: "octo", Since: now, Until: now.Add(time.Hour)}
	if !onlyPauses(after, changed) {
		t.Fatal("changing until is a pause change")
	}
	if onlyPauses(after, before) {
		t.Fatal("a resume skipped the checks")
	}
	after.Label = "other"
	if onlyPauses(before, after) {
		t.Fatal("another change rode along")
	}
}

// CheckedSaved says whether the settings are the repository's own saved
// ones: never for the defaults, a replaced repository or an unknown ID.
func TestCheckedSaved(t *testing.T) {
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	s := &Store{Base: config.Default()}
	st := withID(good("acme/app", at), "42")
	st.MaxAgents = 7
	if err := s.Set(st); err != nil {
		t.Fatal(err)
	}
	if got, own, err := s.CheckedSaved("acme/app", "github.com", "42"); err != nil || !own || got.MaxAgents != 7 {
		t.Fatalf("own: %+v %v %v", got, own, err)
	}
	if got, own, err := s.CheckedSaved("acme/app", "github.com", "43"); !errors.Is(err, ErrReplaced) || own || got.MaxAgents == 7 {
		t.Fatalf("replaced: %+v %v %v", got, own, err)
	}
	if _, own, err := s.CheckedSaved("acme/app", "github.com", ""); !errors.Is(err, ErrRepoIDUnknown) || own {
		t.Fatalf("ID unknown: %v %v", own, err)
	}
	if _, own, err := s.CheckedSaved("acme/none", "github.com", "8"); err != nil || own {
		t.Fatalf("none saved: %v %v", own, err)
	}
}
