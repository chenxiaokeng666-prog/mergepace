package dispatch

import (
	"testing"
	"time"
)

// qaFacts is base() with the QA tester on, a launcher for it and an
// address; nothing has been deployed and it never ran.
func qaFacts(level string) Facts {
	f := base()
	f.Launchers[RoleQA] = 1
	f.QALevel = level
	f.QAAddress = "https://staging.example.com/"
	return f
}

func qaStarts(d Decision) int {
	n := 0
	for _, s := range d.Starts {
		if s.Rule == RuleQA {
			if s.Role != RoleQA {
				return -1
			}
			n++
		}
	}
	return n
}

// Rule 7b, after_deploy: one start per successful deploy, none for a
// deploy it already ran for.
func TestQAAfterDeploy(t *testing.T) {
	t.Parallel()
	f := qaFacts("after_deploy")
	if got := qaStarts(Decide(f)); got != 0 {
		t.Fatalf("nothing deployed: %d starts", got)
	}
	f.QADeployedAt = ago(time.Hour)
	if got := qaStarts(Decide(f)); got != 1 {
		t.Fatalf("a new deploy: %d starts, want 1", got)
	}
	f.QALast = ago(30 * time.Minute) // ran after that deploy
	if got := qaStarts(Decide(f)); got != 0 {
		t.Fatalf("already ran for this deploy: %d starts", got)
	}
	f.QADeployedAt = ago(10 * time.Minute) // a newer deploy
	if got := qaStarts(Decide(f)); got != 1 {
		t.Fatalf("a newer deploy: %d starts, want 1", got)
	}
}

// daily: due from the repository's own time of day, once a day, and two
// repositories don't share one time.
func TestQADaily(t *testing.T) {
	t.Parallel()
	f := qaFacts("daily")
	slot := qaSlot(f.Repo, f.Now)
	f.Now = slot.Add(-time.Minute)
	if got := qaStarts(Decide(f)); got != 0 {
		t.Fatalf("before today's time: %d starts", got)
	}
	f.Now = slot.Add(time.Minute)
	if got := qaStarts(Decide(f)); got != 1 {
		t.Fatalf("after today's time: %d starts, want 1", got)
	}
	f.QALast = slot.Add(30 * time.Second)
	if got := qaStarts(Decide(f)); got != 0 {
		t.Fatalf("already ran today: %d starts", got)
	}
	f.QALast = slot.Add(-12 * time.Hour) // yesterday's
	if got := qaStarts(Decide(f)); got != 1 {
		t.Fatalf("ran yesterday only: %d starts, want 1", got)
	}
	seen := map[time.Time]bool{}
	for _, r := range []string{"acme/a", "acme/b", "acme/c", "acme/d", "acme/e", "acme/f"} {
		seen[qaSlot(r, f.Now)] = true
	}
	if len(seen) < 3 {
		t.Fatalf("daily times not spread over the day: %v", seen)
	}
}

// off, or a value Mergepace can't read, starts none; with no address none
// starts and the hold says what to do; with no launcher the usual hold.
func TestQAGuards(t *testing.T) {
	t.Parallel()
	for _, level := range []string{"off", "hourly", ""} {
		f := qaFacts(level)
		f.QADeployedAt = ago(time.Hour)
		if got := qaStarts(Decide(f)); got != 0 {
			t.Errorf("qa %q: %d starts", level, got)
		}
	}
	f := qaFacts("after_deploy")
	f.QADeployedAt = ago(time.Hour)
	f.QAAddress = ""
	d := Decide(f)
	if qaStarts(d) != 0 || !heldHas(d, "Add the app's address") {
		t.Fatalf("no address: %+v, held %+v", d.Starts, d.Held)
	}
	f = qaFacts("after_deploy")
	f.QADeployedAt = ago(time.Hour)
	f.Launchers[RoleQA] = 0
	d = Decide(f)
	if qaStarts(d) != 0 || !heldHas(d, "turn on the QA tester role") {
		t.Fatalf("no launcher: %+v, held %+v", d.Starts, d.Held)
	}
	f = qaFacts("after_deploy")
	f.QADeployedAt = ago(time.Hour)
	f.QAUnread = true
	if got := qaStarts(Decide(f)); got != 0 {
		t.Fatalf("unread starts: %d starts", got)
	}
}

// Never while starting agents is paused or the repository is in Watch
// only, and not while main is broken.
func TestQAPausedWatchOnlyMainRed(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*Facts){
		"paused":     func(f *Facts) { f.Paused = true },
		"watch only": func(f *Facts) { f.Paused, f.WatchOnly = true, true },
		"main red":   func(f *Facts) { f.MainRed = true },
	} {
		f := qaFacts("after_deploy")
		f.QADeployedAt = ago(time.Hour)
		set(&f)
		if got := qaStarts(Decide(f)); got != 0 {
			t.Errorf("%s: %d QA starts", name, got)
		}
	}
}

// One at a time: a start still working holds the next; once it ended and
// a newer deploy came, one starts. A restart reads the records.
func TestQAOneAtATime(t *testing.T) {
	t.Parallel()
	f := qaFacts("after_deploy")
	f.QADeployedAt = ago(10 * time.Minute)
	f.Starts = []Start{{ID: "s-1", Role: RoleQA, Rule: RuleQA, At: ago(2 * time.Hour), CalledIn: true, LastSeen: ago(time.Minute)}}
	d := Decide(f)
	if qaStarts(d) != 0 || !heldHas(d, "A QA tester is already working") {
		t.Fatalf("one still working: %+v, held %+v", d.Starts, d.Held)
	}
	f.Starts[0].Ended = true
	if got := qaStarts(Decide(f)); got != 1 {
		t.Fatalf("the earlier one ended and a newer deploy came: %d starts", got)
	}
}

// Its start is a rule the role texts know, and no code path here takes
// an outside call: Decide reads only the facts it is given.
func TestQARuleListed(t *testing.T) {
	t.Parallel()
	found := false
	for _, r := range Rules() {
		if r.Rule == RuleQA && r.Role == RoleQA {
			found = true
		}
	}
	if !found {
		t.Fatal("Rules() doesn't list the QA rule")
	}
}
