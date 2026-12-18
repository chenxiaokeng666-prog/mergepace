package web

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// Approving comments from people who can't write are skipped before any
// lookup, so they can't use up the lookups and hide a writer's change
// request: not bots, or anyone GitHub lists as none of the repository's
// (outsiders). An association that isn't sent is looked up
// (TestRepoFactsOutsidersAskLast).
func TestRepoFactsNonWritersDontUseLookups(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.pulls = []string{agentPull(1, "h1", -time.Hour), agentPull(2, "h2", -time.Hour)}
		h.bodies[1], h.bodies[2] = "Closes #11", "Closes #12"
		h.perms["rev"] = "write"
		for _, n := range []int{1, 2} {
			head := fmt.Sprintf("h%d", n)
			notes := []string{noteAs("rev", "COLLABORATOR", verdictNote(head, "Request changes"), -2*time.Hour, false)}
			for i := 0; i < 12; i++ {
				assoc := []string{"NONE", "FIRST_TIMER", "FIRST_TIME_CONTRIBUTOR", "MANNEQUIN"}[i%4]
				notes = append(notes, noteAs(fmt.Sprintf("stranger%d-%d", n, i), assoc, verdictNote(head, "Approve"), -time.Hour+time.Duration(i)*time.Minute, false))
			}
			notes = append(notes, noteAs("helper[bot]", "MEMBER", verdictNote(head, "Approve"), -10*time.Minute, false))
			h.notes[n] = "[" + strings.Join(notes, ",") + "]"
		}
	})
	f := h.facts(t)
	if len(f.ChangesRequested) != 2 || f.ChangesRequested[0].ReviewID != "rev@"+dispatchNow.Add(-2*time.Hour).Format(time.RFC3339) {
		t.Fatalf("changes requested: %+v", f.ChangesRequested)
	}
	if got := h.read("permission"); got != 1 {
		t.Fatalf("%d permission lookups, want 1 (only the collaborator)", got)
	}
}

// #2046: a writer GitHub shows as an outsider (NONE, #524) who isn't the
// pull request's author or an agent account asks for changes by comment:
// looked up after everyone else, and it holds, as the merge rules count it.
// Outsiders' approvals and edited requests still use no lookups, and an
// association that isn't sent is looked up as a contributor's is (one
// grouping with the merge rules, match.StandingOf).
func TestRepoFactsOutsidersAskLast(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.perms["rev"], h.perms["ghost"], h.perms["nobody"], h.perms["stranger"] = "write", "write", "write", "read"
		for n := 1; n <= 4; n++ {
			h.pulls = append(h.pulls, agentPull(n, fmt.Sprintf("h%d", n), -time.Hour))
			h.bodies[n] = fmt.Sprintf("Closes #%d", 10+n)
		}
		// #1: the collaborator approves, then a writer shown as NONE asks.
		h.notes[1] = "[" + noteAs("rev", "COLLABORATOR", verdictNote("h1", "Approve"), -2*time.Hour, false) + "," +
			noteAs("ghost", "NONE", verdictNote("h1", "Request changes"), -time.Hour, false) + "]"
		// #2: the collaborator asks, then 12 outsiders approve and one
		// who can't write asks: the request stands, and neither the
		// approvals nor the later request (the head is held already) use
		// lookups.
		notes := []string{noteAs("rev", "COLLABORATOR", verdictNote("h2", "Request changes"), -2*time.Hour, false)}
		for i := range 12 {
			notes = append(notes, noteAs(fmt.Sprintf("a%02d", i), "NONE", verdictNote("h2", "Approve"), -time.Hour+time.Duration(i)*time.Minute, false))
		}
		notes = append(notes, noteAs("stranger", "FIRST_TIMER", verdictNote("h2", "Request changes"), -30*time.Minute, false))
		h.notes[2] = "[" + strings.Join(notes, ",") + "]"
		// #3: a writer whose association isn't sent asks.
		h.notes[3] = "[" + noteAs("nobody", "", verdictNote("h3", "Request changes"), -time.Hour, false) + "]"
		// #4: the collaborator approves, then an outsider's edited
		// request: it proves nothing and isn't looked up.
		h.notes[4] = "[" + noteAs("rev", "COLLABORATOR", verdictNote("h4", "Approve"), -2*time.Hour, false) + "," +
			noteAs("ghost", "NONE", verdictNote("h4", "Request changes"), -time.Hour, true) + "]"
	})
	f := h.facts(t)
	var got []string
	for _, c := range f.ChangesRequested {
		got = append(got, fmt.Sprintf("#%d %s %v", c.PR, c.ReviewID, c.Writer))
	}
	want := []string{
		"#1 ghost@" + dispatchNow.Add(-time.Hour).Format(time.RFC3339) + " true",
		"#2 rev@" + dispatchNow.Add(-2*time.Hour).Format(time.RFC3339) + " true",
		"#3 nobody@" + dispatchNow.Add(-time.Hour).Format(time.RFC3339) + " true",
	}
	sort.Strings(got)
	if strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Fatalf("changes requested: %v, want %v", got, want)
	}
	if got := h.read("permission"); got != 3 {
		t.Fatalf("%d permission lookups, want 3 (rev, ghost, nobody)", got)
	}
}

// #2046: when the lookups run out before an outsider's request for changes
// newer than a writer's approval can be checked, the reading can't lift a
// hold: the hold the last reading of the head set stays.
func TestRepoFactsOutsiderUncheckedKeepsHold(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.perms["rev"], h.perms["ghost"] = "write", "write"
		h.pulls = []string{agentPull(1, "h1", -time.Hour)}
		h.bodies[1] = "Closes #11"
		h.notes[1] = "[" + noteAs("rev", "COLLABORATOR", verdictNote("h1", "Request changes"), -2*time.Hour, false) + "]"
	})
	asked := "rev@" + dispatchNow.Add(-2*time.Hour).Format(time.RFC3339)
	if f := h.facts(t); len(f.ChangesRequested) != 1 || f.ChangesRequested[0].ReviewID != asked {
		t.Fatalf("first run: changes requested %+v, want rev's", f.ChangesRequested)
	}
	h.set(func() {
		// Outsiders who can't write ask on other pull requests first,
		// using up the outsiders' lookups; then on #1 rev approves and
		// ghost (a writer shown as NONE) asks after.
		var pulls []string
		for n := 2; n < 2+dispatchOutsiderChecks; n++ {
			pulls = append(pulls, agentPull(n, fmt.Sprintf("h%d", n), -time.Hour))
			h.bodies[n] = fmt.Sprintf("Closes #%d", 10+n)
			h.notes[n] = "[" + noteAs(fmt.Sprintf("out%d", n), "NONE", verdictNote(fmt.Sprintf("h%d", n), "Request changes"), -time.Hour, false) + "]"
		}
		h.pulls = append(pulls, agentPull(1, "h1", -time.Minute)) // updated: read again
		h.notes[1] = "[" + noteAs("rev", "COLLABORATOR", verdictNote("h1", "Request changes"), -2*time.Hour, false) + "," +
			noteAs("rev", "COLLABORATOR", verdictNote("h1", "Approve"), -90*time.Minute, false) + "," +
			noteAs("ghost", "NONE", verdictNote("h1", "Request changes"), -time.Hour, false) + "]"
	})
	f := h.facts(t)
	var held bool
	for _, c := range f.ChangesRequested {
		if c.PR == 1 {
			held = c.ReviewID == asked && c.Writer
		}
	}
	if !held {
		t.Fatalf("second run: #1's hold was dropped: %+v", f.ChangesRequested)
	}
}

// #2046: an outsider's request for changes that can't be looked up (the
// outsiders' lookups ran out on other pull requests) never drops a hold a
// writer's review already holds, from a person or from an agent account
// (which the merge rules leave out of ChangesAsked, so this is its only hold).
func TestOutsiderDoesntDropReviewHold(t *testing.T) {
	t.Parallel()

	for _, asker := range []string{"rev", "agent-account"} {
		t.Run(asker, func(t *testing.T) {
			t.Parallel()
			h := newDispatchHost(t)
			h.app.Router.Config.Agents.Authors = []string{"Agent-Account"}
			h.set(func() {
				h.perms[asker] = "write"
				var pulls []string
				for n := 2; n < 2+dispatchOutsiderChecks; n++ {
					pulls = append(pulls, agentPull(n, fmt.Sprintf("h%d", n), -time.Hour))
					h.bodies[n] = fmt.Sprintf("Closes #%d", 10+n)
					h.notes[n] = "[" + noteAs(fmt.Sprintf("out%d", n), "NONE", verdictNote(fmt.Sprintf("h%d", n), "Request changes"), -time.Hour, false) + "]"
				}
				h.pulls = append(pulls, agentPull(1, "h1", -time.Minute))
				h.bodies[1] = "Closes #11"
				h.reviews[1] = `[{"state":"CHANGES_REQUESTED","commit_id":"h1","user":{"login":"` + asker + `"},"submitted_at":"` + dts(-2*time.Hour) + `"}]`
				h.notes[1] = "[" + noteAs("spam", "NONE", verdictNote("h1", "Request changes"), -time.Hour, false) + "]"
			})
			h.facts(t)
			if !h.app.changesHeld(mergeAnswer{Repo: "acme/app", PR: 1, Head: "h1"}) {
				t.Fatal("an outsider's comment dropped a writer's hold")
			}
		})
	}
}

// #2046: outsiders' lookups are counted apart. Outsiders asking for changes
// on pull requests read earlier in a run never use up the lookups a
// contributor who may write (#524) asking on a later one needs, so that hold
// is set as it was before outsiders were looked up.
func TestOutsidersDontUseContributorsLookups(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.perms["lead"] = "write"
		var pulls []string
		for n := 2; n < 2+dispatchOutsiderChecks+dispatchContributorChecks; n++ {
			pulls = append(pulls, agentPull(n, fmt.Sprintf("h%d", n), -time.Hour))
			h.bodies[n] = fmt.Sprintf("Closes #%d", 10+n)
			h.notes[n] = "[" + noteAs(fmt.Sprintf("out%d", n), "NONE", verdictNote(fmt.Sprintf("h%d", n), "Request changes"), -time.Hour, false) + "]"
		}
		h.pulls = append(pulls, agentPull(1, "h1", -time.Minute)) // read last
		h.bodies[1] = "Closes #11"
		h.notes[1] = "[" + noteAs("lead", "CONTRIBUTOR", verdictNote("h1", "Request changes"), -time.Hour, false) + "]"
	})
	f := h.facts(t)
	var held bool
	for _, c := range f.ChangesRequested {
		if c.PR == 1 {
			held = c.Writer
		}
	}
	if !held {
		t.Fatalf("changes requested: %+v, want #1 held by lead", f.ChangesRequested)
	}
	if got := h.read("permission"); got != dispatchOutsiderChecks+1 {
		t.Fatalf("%d permission lookups, want %d (the outsiders' own share, then lead)", got, dispatchOutsiderChecks+1)
	}
}

// #2326 item 1: an outsider's request for changes that couldn't be looked up,
// with no earlier answer for the head, holds it (an unread value counts as
// the strictest) but starts no builder; the reading is kept for the head
// (item 4), so the next run doesn't read the comments again.
func TestOutsiderUncheckedHoldsWithoutEarlierAnswer(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.pulls = append(outsidersUseUpLookups(h), agentPull(1, "h1", -time.Minute))
		h.bodies[1] = "Closes #11"
		h.notes[1] = "[" + noteAs("ghost", "NONE", verdictNote("h1", "Request changes"), -time.Hour, false) + "]"
	})
	f := h.facts(t)
	for _, c := range f.ChangesRequested {
		if c.PR == 1 {
			t.Fatalf("a builder would start for a request nobody checked: %+v", c)
		}
	}
	if !h.app.changesHeld(mergeAnswer{Repo: "acme/app", PR: 1, Head: "h1"}) {
		t.Fatal("an unchecked outsider's request didn't hold the head")
	}
	before := h.read("comments")
	h.facts(t)
	if got := h.read("comments") - before; got != 0 {
		t.Fatalf("the comments were read %d times again on the next run, want the kept reading", got)
	}
	if !h.app.changesHeld(mergeAnswer{Repo: "acme/app", PR: 1, Head: "h1"}) {
		t.Fatal("the hold went on the next run")
	}
}

// #2326: a reading kept while the outsiders' lookups had run out lives only
// dispatchCappedFor, so the next runs read it again while the readings that
// used up the lookups are still kept: its outsider is looked up then, and the
// hold lifts when they may not write. With dispatchSeenFor they would all
// expire together and be read again in the same order, every time.
func TestOutsiderUncheckedLookedUpSoon(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.perms["ghost"] = "read"
		h.pulls = append(outsidersUseUpLookups(h), agentPull(1, "h1", -time.Minute))
		h.bodies[1] = "Closes #11"
		h.notes[1] = "[" + noteAs("ghost", "NONE", verdictNote("h1", "Request changes"), -time.Hour, false) + "]"
	})
	var mu sync.Mutex
	now := dispatchNow
	h.app.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	held := func() bool { return h.app.changesHeld(mergeAnswer{Repo: "acme/app", PR: 1, Head: "h1"}) }
	h.facts(t)
	if !held() {
		t.Fatal("first run: an unchecked outsider's request didn't hold the head")
	}
	if got := h.read("permission"); got != dispatchOutsiderChecks {
		t.Fatalf("first run: %d permission lookups, want %d (out2 to out6)", got, dispatchOutsiderChecks)
	}
	// Runs a minute apart, as the dispatcher's are.
	for i := 1; held(); i++ {
		if i > 3 {
			t.Fatal("ghost was never looked up: the hold stays")
		}
		mu.Lock()
		now = dispatchNow.Add(time.Duration(i) * time.Minute)
		mu.Unlock()
		h.facts(t)
	}
	if got := h.read("permission"); got != dispatchOutsiderChecks+1 {
		t.Fatalf("%d permission lookups, want %d (out2 to out6 once, then ghost)", got, dispatchOutsiderChecks+1)
	}
	for _, c := range h.facts(t).ChangesRequested {
		if c.PR == 1 {
			t.Fatalf("a builder would start for a non-writer's request: %+v", c)
		}
	}
}

// #2326 item 1: a review asking for changes from someone who may not write
// still starts its builder when an outsider's newer request couldn't be
// looked up, and now holds the head too.
func TestOutsiderUncheckedHoldsNonWriterReview(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.perms["visitor"] = "read"
		h.pulls = append(outsidersUseUpLookups(h), agentPull(1, "h1", -time.Minute))
		h.bodies[1] = "Closes #11"
		h.reviews[1] = `[{"state":"CHANGES_REQUESTED","commit_id":"h1","user":{"login":"visitor"},"submitted_at":"` + dts(-2*time.Hour) + `"}]`
		h.notes[1] = "[" + noteAs("ghost", "NONE", verdictNote("h1", "Request changes"), -time.Hour, false) + "]"
	})
	f := h.facts(t)
	var found bool
	for _, c := range f.ChangesRequested {
		if c.PR == 1 {
			found = c.Writer && c.ReviewID == "visitor@"+dispatchNow.Add(-2*time.Hour).Format(time.RFC3339)
		}
	}
	if !found {
		t.Fatalf("changes requested %+v, want visitor's review, held", f.ChangesRequested)
	}
}

// #2326 item 1: an earlier answer for the head that didn't hold (a
// non-writer's review) doesn't stand in for an outsider's newer request that
// couldn't be looked up: the head is held, and no builder starts again for
// the review a writer's newer verdict replaced.
func TestOutsiderUncheckedIgnoresEarlierNonWriterAnswer(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.perms["visitor"], h.perms["lead"], h.perms["ghost"] = "read", "write", "write"
		h.pulls = []string{agentPull(1, "h1", -time.Hour)}
		h.bodies[1] = "Closes #11"
		h.reviews[1] = `[{"state":"CHANGES_REQUESTED","commit_id":"h1","user":{"login":"visitor"},"submitted_at":"` + dts(-2*time.Hour) + `"}]`
	})
	if f := h.facts(t); len(f.ChangesRequested) != 1 || f.ChangesRequested[0].Writer {
		t.Fatalf("first run: changes requested %+v, want visitor's, not held", f.ChangesRequested)
	}
	h.set(func() {
		h.pulls = append(outsidersUseUpLookups(h), agentPull(1, "h1", -time.Minute)) // updated: read again
		h.notes[1] = "[" + noteAs("lead", "MEMBER", verdictNote("h1", "Approve"), -90*time.Minute, false) + "," +
			noteAs("ghost", "NONE", verdictNote("h1", "Request changes"), -time.Hour, false) + "]"
	})
	f := h.facts(t)
	for _, c := range f.ChangesRequested {
		if c.PR == 1 {
			t.Fatalf("second run: a builder would start for a replaced review: %+v", c)
		}
	}
	if !h.app.changesHeld(mergeAnswer{Repo: "acme/app", PR: 1, Head: "h1"}) {
		t.Fatal("second run: an unchecked outsider's request didn't hold the head")
	}
}

// #2326 item 4: the outsiders' pass is skipped when a writer's review already
// asks for changes on the head: no lookup is spent on the outsider.
func TestOutsiderNotLookedUpWhenHeld(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.perms["rev"], h.perms["ghost"] = "write", "read"
		h.pulls = []string{agentPull(1, "h1", -time.Minute)}
		h.bodies[1] = "Closes #11"
		h.reviews[1] = `[{"state":"CHANGES_REQUESTED","commit_id":"h1","user":{"login":"rev"},"submitted_at":"` + dts(-2*time.Hour) + `"}]`
		h.notes[1] = "[" + noteAs("ghost", "NONE", verdictNote("h1", "Request changes"), -time.Hour, false) + "]"
	})
	f := h.facts(t)
	if len(f.ChangesRequested) != 1 || !f.ChangesRequested[0].Writer {
		t.Fatalf("changes requested %+v, want rev's, held", f.ChangesRequested)
	}
	if got := h.read("permission"); got != 1 {
		t.Fatalf("%d permission lookups, want 1 (rev only)", got)
	}
}

// #2326 item 2: verdicts with no author association (or one not known) are
// looked up after contributors', so they can't use up the contributors'
// lookups before a contributor writer's request on the same pull request is
// checked; a newer one left unchecked doesn't lift that request.
func TestUnknownAssociationAfterContributors(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.perms["lead"] = "write"
		h.pulls = []string{agentPull(1, "h1", -time.Minute)}
		h.bodies[1] = "Closes #11"
		notes := []string{noteAs("lead", "CONTRIBUTOR", verdictNote("h1", "Request changes"), -2*time.Hour, false)}
		for i := 0; i < dispatchContributorChecks+1; i++ {
			login := fmt.Sprintf("anon%d", i)
			h.perms[login] = "read"
			notes = append(notes, noteAs(login, "", verdictNote("h1", "Approve"), -time.Hour+time.Duration(i)*time.Minute, false))
		}
		h.notes[1] = "[" + strings.Join(notes, ",") + "]"
	})
	f := h.facts(t)
	if len(f.ChangesRequested) != 1 || !f.ChangesRequested[0].Writer {
		t.Fatalf("changes requested %+v, want lead's, held", f.ChangesRequested)
	}
	if got := h.read("permission"); got != 1+dispatchUnknownChecks {
		t.Fatalf("%d permission lookups, want %d (lead first, then the unknown ones' own share)", got, 1+dispatchUnknownChecks)
	}
}

// #2326 item 2, the other way round: contributors can't crowd out a newer
// request from a writer whose association isn't known. When the
// contributors' pass runs out of lookups, the next pass still reads what is
// newer than the comment it couldn't look up: a writer's request there holds
// (as on main, which read them all newest first), and a newer approval there
// doesn't count while an older verdict is left unchecked.
func TestContributorsDontCrowdOutUnknownAssociation(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, verdict string
		held          bool
	}{
		{"request holds", "Request changes", true},
		{"approval left unchecked", "Approve", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newDispatchHost(t)
			h.set(func() {
				h.perms["anon"] = "write"
				h.pulls = []string{agentPull(1, "h1", -time.Minute)}
				h.bodies[1] = "Closes #11"
				var notes []string
				for i := 0; i < dispatchContributorChecks+1; i++ {
					login := fmt.Sprintf("contrib%d", i)
					h.perms[login] = "read"
					notes = append(notes, noteAs(login, "CONTRIBUTOR", verdictNote("h1", "Approve"), -2*time.Hour+time.Duration(i)*time.Minute, false))
				}
				notes = append(notes, noteAs("anon", "", verdictNote("h1", tc.verdict), -time.Hour, false))
				h.notes[1] = "[" + strings.Join(notes, ",") + "]"
			})
			f := h.facts(t)
			held := h.app.changesHeld(mergeAnswer{Repo: "acme/app", PR: 1, Head: "h1"})
			if held != tc.held {
				t.Fatalf("held %v, want %v (changes requested %+v)", held, tc.held, f.ChangesRequested)
			}
			if tc.held && (len(f.ChangesRequested) != 1 || !f.ChangesRequested[0].Writer) {
				t.Fatalf("changes requested %+v, want anon's, held", f.ChangesRequested)
			}
			if !tc.held && len(f.ChangesRequested) != 0 {
				t.Fatalf("changes requested %+v, want none", f.ChangesRequested)
			}
			if got := h.read("permission"); got != dispatchContributorChecks+1 {
				t.Fatalf("%d permission lookups, want %d (the contributors' share, then anon)", got, dispatchContributorChecks+1)
			}
		})
	}
}

// #776: contributors can't use up the lookups. Once they have used their
// share (dispatchContributorChecks), an agent account's verdict on a later
// pull request is still checked, and so is the pull request author's on one
// where contributors also wrote older verdicts.
func TestRepoFactsContributorsDontUseUpAgentLookups(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.app.Router.Config.Agents.Authors = []string{"Agent-Account"}
	agentPR, authorPR := dispatchWriterChecks+1, dispatchWriterChecks+2
	h.set(func() {
		// A contributor on each of the first pull requests, as many as all
		// the lookups, who may only read.
		for n := 1; n <= dispatchWriterChecks; n++ {
			login := fmt.Sprintf("outsider%d", n)
			h.pulls = append(h.pulls, agentPull(n, fmt.Sprintf("h%d", n), -time.Hour))
			h.bodies[n] = fmt.Sprintf("Closes #%d", 100+n)
			h.perms[login] = "read"
			h.notes[n] = "[" + noteAs(login, "CONTRIBUTOR", verdictNote(fmt.Sprintf("h%d", n), "Request changes"), -30*time.Minute, false) + "]"
		}
		h.perms["agent-account"], h.perms["alex"] = "write", "admin"
		// The agent account asks for changes.
		ha := fmt.Sprintf("h%d", agentPR)
		h.pulls = append(h.pulls, agentPull(agentPR, ha, -time.Hour))
		h.bodies[agentPR] = fmt.Sprintf("Closes #%d", 100+agentPR)
		h.notes[agentPR] = "[" + noteAs("agent-account", "NONE", verdictNote(ha, "Request changes"), -30*time.Minute, false) + "]"
		// More contributors approved, then the pull request's author asked
		// for changes.
		hb := fmt.Sprintf("h%d", authorPR)
		h.pulls = append(h.pulls, agentPull(authorPR, hb, -time.Hour))
		h.bodies[authorPR] = fmt.Sprintf("Closes #%d", 100+authorPR)
		h.notes[authorPR] = "[" + noteAs("outsider-a", "CONTRIBUTOR", verdictNote(hb, "Approve"), -50*time.Minute, false) + "," +
			noteAs("outsider-b", "CONTRIBUTOR", verdictNote(hb, "Approve"), -40*time.Minute, false) + "," +
			noteAs("alex", "CONTRIBUTOR", verdictNote(hb, "Request changes"), -20*time.Minute, false) + "]"
	})
	f := h.facts(t)
	var got []string
	for _, c := range f.ChangesRequested {
		got = append(got, fmt.Sprintf("#%d %s", c.PR, c.Task))
	}
	want := fmt.Sprintf("#%d #%d, #%d #%d", agentPR, 100+agentPR, authorPR, 100+authorPR)
	if strings.Join(got, ", ") != want {
		t.Fatalf("changes requested: %v, want %s", got, want)
	}
	if got := h.read("permission"); got != dispatchContributorChecks+2 {
		t.Fatalf("%d permission lookups, want %d (the contributors' share, then the agent account and the author)", got, dispatchContributorChecks+2)
	}
}

// #2326: more outsiders asking for changes on one pull request than a run
// can look up (dispatchOutsiderChecks) don't hold it for good: the ones
// found not to write are kept for the head, so the next reading looks up the
// others, and the hold lifts once every one of them is checked.
func TestOutsidersOnOnePullGetThrough(t *testing.T) {
	t.Parallel()

	n := dispatchOutsiderChecks + 1
	h := newDispatchHost(t)
	h.set(func() {
		h.pulls = []string{agentPull(1, "h1", -time.Minute)}
		h.bodies[1] = "Closes #11"
		var notes []string
		for i := 0; i < n; i++ {
			login := fmt.Sprintf("ghost%d", i)
			h.perms[login] = "read"
			notes = append(notes, noteAs(login, "NONE", verdictNote("h1", "Request changes"), -time.Hour+time.Duration(i)*time.Minute, false))
		}
		h.notes[1] = "[" + strings.Join(notes, ",") + "]"
	})
	var mu sync.Mutex
	now := dispatchNow
	h.app.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	held := func() bool { return h.app.changesHeld(mergeAnswer{Repo: "acme/app", PR: 1, Head: "h1"}) }
	h.facts(t)
	if !held() {
		t.Fatal("first run: an outsider's request nobody could check didn't hold the head")
	}
	// Runs a minute apart, as the dispatcher's are.
	for i := 1; held(); i++ {
		if i > 5 {
			t.Fatalf("still held after %d runs and %d permission lookups: the same outsiders are looked up again", i, h.read("permission"))
		}
		mu.Lock()
		now = dispatchNow.Add(time.Duration(i) * time.Minute)
		mu.Unlock()
		h.facts(t)
	}
	if got := h.read("permission"); got != n {
		t.Fatalf("%d permission lookups, want %d (each outsider once)", got, n)
	}
	for _, c := range h.facts(t).ChangesRequested {
		if c.PR == 1 {
			t.Fatalf("a builder would start for non-writers' requests: %+v", c)
		}
	}
}

// #2326: an outsider found not to write is looked up again, as a new
// reading would on main, once they or anyone else write on the pull request
// or the answer is older than dispatchSeenFor: one who gains write access
// and asks again holds the head. While nothing changes the answer stands,
// so they aren't looked up on every reading.
func TestOutsiderClearedLookedUpAgain(t *testing.T) {
	t.Parallel()
	first := noteAs("ghost", "NONE", verdictNote("h1", "Request changes"), -time.Hour, false)
	for _, c := range []struct {
		name  string
		after time.Duration // the second reading, after the first
		again bool          // ghost posts a newer request too
		moved bool          // the pull request's update time moves
		held  bool
	}{
		{name: "nothing changed", after: 3 * time.Minute},
		{name: "asks again", after: 3 * time.Minute, again: true, moved: true, held: true},
		{name: "someone else wrote", after: 3 * time.Minute, moved: true, held: true},
		{name: "answer too old", after: dispatchSeenFor + time.Minute, held: true},
	} {
		h := newDispatchHost(t)
		h.set(func() {
			h.pulls = []string{agentPull(1, "h1", -30*time.Minute)}
			h.bodies[1] = "Closes #11"
			h.perms["ghost"] = "read"
			h.notes[1] = "[" + first + "]"
		})
		var mu sync.Mutex
		now := dispatchNow
		h.app.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
		held := func() bool { return h.app.changesHeld(mergeAnswer{Repo: "acme/app", PR: 1, Head: "h1"}) }
		h.facts(t)
		if held() || h.read("permission") != 1 {
			t.Fatalf("%s: first run held %v after %d lookups, want no hold after one", c.name, held(), h.read("permission"))
		}
		mu.Lock()
		now = dispatchNow.Add(c.after)
		mu.Unlock()
		h.set(func() {
			h.perms["ghost"] = "write"
			if c.again {
				h.notes[1] = "[" + first + "," + noteAs("ghost", "NONE", verdictNote("h1", "Request changes"), time.Minute, false) + "]"
			}
			if c.moved {
				h.pulls = []string{agentPull(1, "h1", 2*time.Minute)}
			}
		})
		h.facts(t)
		if held() != c.held {
			t.Errorf("%s: held %v, want %v", c.name, held(), c.held)
		}
		if want := map[bool]int{false: 1, true: 2}[c.held]; h.read("permission") != want {
			t.Errorf("%s: %d permission lookups, want %d", c.name, h.read("permission"), want)
		}
	}
}

// #2326 item 6: an outsider's request for changes keeps holding after their
// own later approving review, as the merge decision counts it
// (changesAsked); a newer review verdict by anyone else still lifts it, and
// an outsider who can't write never holds.
func TestOutsiderRequestStandsAfterOwnApproval(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.perms["ghost"], h.perms["rev"], h.perms["stranger"] = "write", "write", "read"
		for n := 1; n <= 4; n++ {
			h.pulls = append(h.pulls, agentPull(n, fmt.Sprintf("h%d", n), -time.Hour))
			h.bodies[n] = fmt.Sprintf("Closes #%d", 10+n)
		}
		approve := func(login, head string, ago time.Duration) string {
			return `{"state":"APPROVED","commit_id":"` + head + `","user":{"login":"` + login + `"},"submitted_at":"` + dts(ago) + `"}`
		}
		// #1: a writer shown as NONE asks, then approves by review.
		h.notes[1] = "[" + noteAs("ghost", "NONE", verdictNote("h1", "Request changes"), -2*time.Hour, false) + "]"
		h.reviews[1] = "[" + approve("ghost", "h1", -time.Hour) + "]"
		// #2: the same, after an older approval by someone else.
		h.notes[2] = "[" + noteAs("ghost", "NONE", verdictNote("h2", "Request changes"), -2*time.Hour, false) + "]"
		h.reviews[2] = "[" + approve("rev", "h2", -3*time.Hour) + "," + approve("ghost", "h2", -time.Hour) + "]"
		// #3: ghost asks and approves, then rev approves: a review never
		// lifts a request made by comment, whoever gives it (#2400).
		h.notes[3] = "[" + noteAs("ghost", "NONE", verdictNote("h3", "Request changes"), -3*time.Hour, false) + "]"
		h.reviews[3] = "[" + approve("ghost", "h3", -2*time.Hour) + "," + approve("rev", "h3", -time.Hour) + "]"
		// #4: an outsider who can't write asks, then approves.
		h.notes[4] = "[" + noteAs("stranger", "NONE", verdictNote("h4", "Request changes"), -2*time.Hour, false) + "]"
		h.reviews[4] = "[" + approve("stranger", "h4", -time.Hour) + "]"
	})
	f := h.facts(t)
	var got []string
	for _, c := range f.ChangesRequested {
		got = append(got, fmt.Sprintf("#%d %s %v", c.PR, c.ReviewID, c.Writer))
	}
	at := "ghost@" + dispatchNow.Add(-2*time.Hour).Format(time.RFC3339) + " true"
	want := []string{"#1 " + at, "#2 " + at, "#3 ghost@" + dispatchNow.Add(-3*time.Hour).Format(time.RFC3339) + " true"}
	sort.Strings(got)
	if strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Fatalf("changes requested: %v, want %v", got, want)
	}
	for _, n := range []int{1, 2, 3} {
		if !h.app.changesHeld(mergeAnswer{Repo: "acme/app", PR: n, Head: fmt.Sprintf("h%d", n)}) {
			t.Fatalf("#%d: a later approving review lifted the outsider's request", n)
		}
	}
}

// Outsiders' reviews asking for changes, which anyone can leave on a public
// repository, are looked up last and within the outsiders' own lookups:
// many of them on one pull request never use up the lookups another pull
// request's writer request needs, and a writer's older request on the same
// pull request is still found.
func TestRepoFactsOutsiderReviewsDontStarveWriters(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		var reviews []string
		// The writer's request, older than all the outsiders'.
		reviews = append(reviews, `{"state":"CHANGES_REQUESTED","commit_id":"h1","user":{"login":"boss"},"author_association":"MEMBER","submitted_at":"`+dts(-5*time.Hour)+`"}`)
		for i := 0; i < 2*dispatchWriterChecks; i++ {
			reviews = append(reviews, fmt.Sprintf(`{"state":"CHANGES_REQUESTED","commit_id":"h1","user":{"login":"spam%d"},"author_association":"NONE","submitted_at":%q}`, i, dts(-4*time.Hour+time.Duration(i)*time.Minute)))
		}
		h.pulls = append(h.pulls, agentPull(1, "h1", -time.Hour), agentPull(2, "h2", -time.Hour))
		h.bodies[1] = "Closes #101"
		h.bodies[2] = "Closes #102"
		h.reviews[1] = "[" + strings.Join(reviews, ",") + "]"
		h.perms["boss"] = "write"
		h.reviews[2] = `[{"state":"CHANGES_REQUESTED","commit_id":"h2","user":{"login":"rev2"},"author_association":"MEMBER","submitted_at":"` + dts(-2*time.Hour) + `"}]`
		h.perms["rev2"] = "write"
	})
	for run := 1; run <= 3; run++ {
		f := h.facts(t)
		if got := changeFor(f, 1); got == nil || !got.Writer || got.ReviewID != "boss@"+dts(-5*time.Hour) {
			t.Fatalf("run %d: #1's writer request behind the outsiders', held: %+v", run, got)
		}
		if got := changeFor(f, 2); got == nil || !got.Writer {
			t.Fatalf("run %d: #2's writer request, held: %+v", run, got)
		}
	}
	if got := h.read("permission"); got != 2 {
		t.Fatalf("%d permission lookups, want 2 (boss and rev2; no outsider once a writer holds)", got)
	}
}

// Outsiders' reviews past the outsiders' lookups hold the head (an
// outsider may be a writer, #524, and an unread value counts as the
// strictest), and their lookups never come out of the people's: another
// pull request's writer request is still held.
func TestRepoFactsOutsiderReviewsPastTheirLookupsHold(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		var reviews []string
		for i := 0; i < 2*dispatchWriterChecks; i++ {
			reviews = append(reviews, fmt.Sprintf(`{"state":"CHANGES_REQUESTED","commit_id":"h1","user":{"login":"spam%d"},"author_association":"NONE","submitted_at":%q}`, i, dts(-4*time.Hour+time.Duration(i)*time.Minute)))
		}
		h.pulls = append(h.pulls, agentPull(1, "h1", -time.Hour), agentPull(2, "h2", -time.Hour))
		h.bodies[1] = "Closes #101"
		h.bodies[2] = "Closes #102"
		h.reviews[1] = "[" + strings.Join(reviews, ",") + "]"
		h.reviews[2] = `[{"state":"CHANGES_REQUESTED","commit_id":"h2","user":{"login":"rev2"},"author_association":"MEMBER","submitted_at":"` + dts(-2*time.Hour) + `"}]`
		h.perms["rev2"] = "write"
	})
	f := h.facts(t)
	if got := changeFor(f, 1); got == nil || !got.Writer {
		t.Fatalf("#1: outsiders' requests past their lookups, held: %+v", got)
	}
	if got := changeFor(f, 2); got == nil || !got.Writer {
		t.Fatalf("#2's writer request, held: %+v", got)
	}
	if got := h.read("permission"); got != dispatchOutsiderChecks+1 {
		t.Fatalf("%d permission lookups, want %d (the outsiders' own, and rev2)", got, dispatchOutsiderChecks+1)
	}
}
