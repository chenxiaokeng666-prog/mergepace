package dispatch

import (
	"testing"
	"time"
)

// securityFacts is base() with the security reviewer on and a launcher for
// it; nothing merged and it never ran.
func securityFacts(level string) Facts {
	f := base()
	f.Launchers[RoleSecurity] = 1
	f.SecurityLevel = level
	return f
}

func securityStarts(d Decision) int {
	n := 0
	for _, s := range d.Starts {
		if s.Rule == RuleSecurity {
			if s.Role != RoleSecurity {
				return -1
			}
			n++
		}
	}
	return n
}

// risky_merges: one start once 10 minutes have passed since the newest risky
// merge (a burst makes one), none for a merge it already looked at.
func TestSecurityRiskyMerges(t *testing.T) {
	t.Parallel()
	f := securityFacts("risky_merges")
	if got := securityStarts(Decide(f)); got != 0 {
		t.Fatalf("nothing merged: %d starts", got)
	}
	f.SecurityRiskyAt = ago(5 * time.Minute)
	if got := securityStarts(Decide(f)); got != 0 {
		t.Fatalf("burst still going: %d starts", got)
	}
	f.SecurityRiskyAt = ago(SecurityBurst + time.Minute)
	if got := securityStarts(Decide(f)); got != 1 {
		t.Fatalf("a risky merge: %d starts, want 1", got)
	}
	f.SecurityLast = ago(time.Minute) // ran after that merge
	if got := securityStarts(Decide(f)); got != 0 {
		t.Fatalf("already looked at it: %d starts", got)
	}
	f.SecurityRiskyAt = ago(SecurityBurst + 30*time.Second) // newer than the last start? no: last is newer
	f.SecurityLast = ago(2 * SecurityBurst)
	if got := securityStarts(Decide(f)); got != 1 {
		t.Fatalf("a newer risky merge: %d starts, want 1", got)
	}
	// Merges that touched nothing risky start nothing.
	g := securityFacts("risky_merges")
	g.SecurityMergedAt = ago(time.Hour)
	if got := securityStarts(Decide(g)); got != 0 {
		t.Fatalf("a merge with no risky files: %d starts", got)
	}
}

// weekly: once a week if anything merged, at the repository's own time of
// the week, and two repositories don't share one time.
func TestSecurityWeekly(t *testing.T) {
	t.Parallel()
	f := securityFacts("weekly")
	f.SecurityMergedAt = ago(time.Hour)
	due := securityDue(f.Repo, time.Time{}, f.Now)
	f.Now = due.Add(-time.Minute)
	if got := securityStarts(Decide(f)); got != 0 {
		t.Fatalf("before this week's time: %d starts", got)
	}
	f.Now = due.Add(time.Minute)
	f.SecurityMergedAt = f.Now.Add(-time.Hour)
	if got := securityStarts(Decide(f)); got != 1 {
		t.Fatalf("after this week's time: %d starts, want 1", got)
	}
	f.SecurityMergedAt = time.Time{}
	if got := securityStarts(Decide(f)); got != 0 {
		t.Fatalf("nothing merged: %d starts", got)
	}
	f.SecurityMergedAt = f.Now.Add(-time.Hour)
	f.SecurityLast = f.Now.Add(-3 * 24 * time.Hour)
	f.SecurityMergedAt = f.Now.Add(-time.Hour)
	if got := securityStarts(Decide(f)); got != 0 {
		t.Fatalf("ran 3 days ago: %d starts", got)
	}
	f.SecurityLast = f.Now.Add(-7*24*time.Hour - time.Minute)
	if got := securityStarts(Decide(f)); got != 1 {
		t.Fatalf("ran a week ago: %d starts, want 1", got)
	}
	seen := map[time.Time]bool{}
	for _, r := range []string{"acme/a", "acme/b", "acme/c", "acme/d", "acme/e", "acme/f"} {
		seen[securityDue(r, time.Time{}, f.Now)] = true
	}
	if len(seen) < 3 {
		t.Fatalf("weekly times not spread over the week: %v", seen)
	}
}

// off, or a value Mergepace can't read, starts none; with no launcher the
// usual hold; facts that couldn't be read start none.
func TestSecurityGuards(t *testing.T) {
	t.Parallel()
	for _, level := range []string{"off", "daily", ""} {
		f := securityFacts(level)
		f.SecurityRiskyAt, f.SecurityMergedAt = ago(time.Hour), ago(time.Hour)
		if got := securityStarts(Decide(f)); got != 0 {
			t.Errorf("security %q: %d starts", level, got)
		}
	}
	f := securityFacts("risky_merges")
	f.SecurityRiskyAt = ago(time.Hour)
	f.Launchers[RoleSecurity] = 0
	d := Decide(f)
	if securityStarts(d) != 0 || !heldHas(d, "turn on the security reviewer role") {
		t.Fatalf("no launcher: %+v, held %+v", d.Starts, d.Held)
	}
	f = securityFacts("risky_merges")
	f.SecurityRiskyAt = ago(time.Hour)
	f.SecurityUnread = true
	if got := securityStarts(Decide(f)); got != 0 {
		t.Fatalf("unread starts: %d starts", got)
	}
}

// Never while starting agents is paused or the repository is in Watch only,
// and not while main is broken.
func TestSecurityPausedWatchOnlyMainRed(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*Facts){
		"paused":     func(f *Facts) { f.Paused = true },
		"watch only": func(f *Facts) { f.Paused, f.WatchOnly = true, true },
		"main red":   func(f *Facts) { f.MainRed = true },
	} {
		f := securityFacts("risky_merges")
		f.SecurityRiskyAt = ago(time.Hour)
		set(&f)
		if got := securityStarts(Decide(f)); got != 0 {
			t.Errorf("%s: %d security starts", name, got)
		}
	}
}

// One at a time: a start still working holds the next; once it ended and a
// newer risky merge came, one starts.
func TestSecurityOneAtATime(t *testing.T) {
	t.Parallel()
	f := securityFacts("risky_merges")
	f.SecurityRiskyAt = ago(30 * time.Minute)
	f.Starts = []Start{{ID: "s-1", Role: RoleSecurity, Rule: RuleSecurity, At: ago(2 * time.Hour), CalledIn: true, LastSeen: ago(time.Minute)}}
	d := Decide(f)
	if securityStarts(d) != 0 || !heldHas(d, "A security reviewer is already working") {
		t.Fatalf("one still working: %+v, held %+v", d.Starts, d.Held)
	}
	f.Starts[0].Ended = true
	if got := securityStarts(Decide(f)); got != 1 {
		t.Fatalf("the earlier one ended and a newer merge came: %d starts", got)
	}
}

// Its start is a rule the role texts know, and a dispatcher start.
func TestSecurityRuleListed(t *testing.T) {
	t.Parallel()
	found := false
	for _, r := range Rules() {
		if r.Rule == RuleSecurity && r.Role == RoleSecurity {
			found = true
		}
	}
	if !found {
		t.Fatal("Rules() doesn't list the security rule")
	}
}
