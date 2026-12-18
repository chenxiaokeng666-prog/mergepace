package web

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/route"
)

// While main is red, an unread entry carries whether its pull request is the
// fix for main (#821), and each is named in a hold: reviews go on while
// main is red (#3939).
func TestRepoFactsUnreadTaskFixMain(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	fix := fixMainOnClaim(h, 1, "h1")
	h.set(func() {
		h.pulls = []string{fix, agentPull(2, "h2", -time.Hour)}
		h.bodies[2] = "Closes #149"
		h.red = true
		h.failing["pull"] = true
	})
	h.app.keepAnswer(answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, false))
	h.app.keepAnswer(answer(2, "h2", github.ChecksPassing, mergerule.ReviewerAgent, false))
	if _, err := h.leases.Grant("acme/app", "builder-1", "#7", []string{"a.go"}, time.Hour, dispatchNow); err != nil {
		t.Fatal(err)
	}
	f := h.facts(t)
	if !f.MainRed || !slices.Equal(f.UnreadTask, []dispatch.UnreadPR{{PR: 1, FixMain: true}, {PR: 2}}) {
		t.Fatalf("red main, tasks unreadable: unread %+v", f.UnreadTask)
	}
	d := dispatch.Decide(dispatch.Facts{Now: dispatchNow, RepoFacts: f, StartFacts: dispatch.StartFacts{Budget: 10}})
	var held []string
	for _, x := range d.Held {
		held = append(held, x.Why)
	}
	all := strings.Join(held, "\n")
	if !strings.Contains(all, "#1 waits for a review, but its task couldn't be read") || !strings.Contains(all, "#2 waits for a review, but its task couldn't be read") {
		t.Fatalf("held %q; want #1 and #2 named", held)
	}
}

// While main is red, the open pull request that fixes it is marked, so its
// review and merge go on (#693), and it holds the fix-main task, so no other
// fixer is started. Another agent pull request, or a fork's, isn't marked.
func TestRepoFactsFixMainPull(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	fork := fixMainOnClaim(h, 4, "h4")
	fork = strings.Replace(fork, `"repo":{"full_name":"acme/app"}},"base"`, `"repo":{"full_name":"someone/app"}},"base"`, 1)
	h.set(func() {
		h.pulls = []string{fixMainOnClaim(h, 1, "h1"), agentPull(2, "h2", -time.Hour), fixMainOnClaim(h, 3, "h3"), fork}
	})
	h.app.keepAnswer(answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, false))
	h.app.keepAnswer(answer(2, "h2", github.ChecksPassing, mergerule.ReviewerAgent, false))
	h.app.keepAnswer(answer(3, "h3", github.ChecksPassing, mergerule.AgentMerges, true))
	h.app.keepAnswer(answer(4, "h4", github.ChecksPassing, mergerule.ReviewerAgent, false))

	// Green main: nothing fixes main, so nothing is marked.
	f := h.facts(t)
	if f.FixMainHeld {
		t.Fatalf("green main: fix-main held: %+v", f)
	}
	for _, w := range append(f.WaitingReview, f.ReadyToMerge...) {
		if w.FixMain {
			t.Fatalf("green main: #%d marked as the fix for main", w.PR)
		}
	}

	h.set(func() { h.red = true })
	f = h.facts(t)
	if !f.MainRed || !f.FixMainHeld || len(f.FixMainRefused) != 0 {
		t.Fatalf("red main with its fix open: %+v", f)
	}
	marked := map[int]bool{}
	for _, w := range append(f.WaitingReview, f.ReadyToMerge...) {
		marked[w.PR] = w.FixMain
	}
	if !marked[1] || marked[2] || !marked[3] || marked[4] {
		t.Fatalf("marked = %v, want #1 and #3 only (waiting %+v, ready %+v)", marked, f.WaitingReview, f.ReadyToMerge)
	}

	// The fixer still holds the claim: its pull request isn't reviewed yet.
	if _, err := h.leases.Grant("acme/app", "builder-1", dispatch.FixMainTask, nil, time.Hour, dispatchNow); err != nil {
		t.Fatal(err)
	}
	f = h.facts(t)
	for _, w := range f.WaitingReview {
		if w.PR == 1 && !w.TaskHeld {
			t.Fatalf("#1 while its fixer holds the claim: %+v", w)
		}
	}
	d := dispatch.Decide(dispatch.Facts{Now: dispatchNow, RepoFacts: f, StartFacts: dispatch.StartFacts{Budget: 24,
		Launchers: map[dispatch.Role]int{dispatch.RoleBuilder: 1, dispatch.RoleReviewer: 1}}})
	if len(d.Starts) != 1 || d.Starts[0].Rule != dispatch.RuleMerge || d.Starts[0].PR != 3 {
		t.Fatalf("starts = %+v, want only a merger for #3", d.Starts)
	}
}

// fixMainOnClaim is agent pull request n (head sha head) as the fix for
// main by Mergepace's records (#3061): opened half an hour ago, saying
// "Fixes mergepace:fix-main", on the branch a fix-main claim's
// claim_granted event names, which it records.
func fixMainOnClaim(h *dispatchHost, n int, head string) string {
	id := fmt.Sprintf("fix-%d", n)
	if h.app.Router.Events == nil {
		// The router's own log: the server's (h.app.Events) would add its
		// event-driven reads to the ones these tests count.
		h.app.Router.Events = &events.Log{}
	}
	l := lease.Lease{ID: id, Repo: "acme/app", Agent: "builder-1", Task: route.FixMainRef}
	h.app.Router.Events.Add(events.Event{At: dispatchNow.Add(-30 * time.Minute), Repo: "acme/app", Kind: events.ClaimGranted,
		Agent: l.Agent, Task: route.FixMainRef, Detail: h.app.Router.FixMainDetail(l, "")})
	pr := agentPull(n, head, -time.Hour)
	pr = strings.Replace(pr, fmt.Sprintf(`"ref":"claude/%d-x"`, n), `"ref":"`+route.FixMainBranch("claude/", id)+`"`, 1)
	pr = strings.Replace(pr, `"created_at":"`+dts(-48*time.Hour)+`"`, `"created_at":"`+dts(-30*time.Minute)+`"`, 1)
	return strings.Replace(pr, `{"number":`, `{"body":"Fixes mergepace:fix-main","number":`, 1)
}

// #3061: while main is red, a pull request that only says it fixes main,
// on a branch Mergepace never named for a fix-main claim, is the fix for
// neither the merge brake nor the dispatcher: it isn't marked, doesn't hold
// the fix-main task (a fixer is started), and is named in Held with what
// to do, as the merge brake refuses it.
func TestRepoFactsRefusedFixMainPull(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	fixMainOnClaim(h, 9, "h9") // a claim of this break, on another branch
	marked := strings.Replace(agentPull(1, "h1", -time.Hour), `{"number":`, `{"body":"Fixes mergepace:fix-main","number":`, 1)
	marked = strings.Replace(marked, `"created_at":"`+dts(-48*time.Hour)+`"`, `"created_at":"`+dts(-30*time.Minute)+`"`, 1)
	h.set(func() {
		h.pulls = []string{marked}
		h.red = true
	})
	h.app.keepAnswer(answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, false))
	f := h.facts(t)
	if !f.MainRed || f.FixMainHeld || !slices.Equal(f.FixMainRefused, []int{1}) {
		t.Fatalf("red main, marked pull request on its own branch: held %v, refused %v", f.FixMainHeld, f.FixMainRefused)
	}
	for _, w := range append(f.WaitingReview, f.ReadyToMerge...) {
		if w.FixMain {
			t.Fatalf("#%d marked as the fix for main on what it says", w.PR)
		}
	}
	if ms, err := h.app.Router.MainState(context.Background(), "acme/app"); err != nil || len(ms.FixPulls) != 0 {
		t.Fatalf("the merge brake counts %+v (%v) as the fix", ms, err)
	}
	d := dispatch.Decide(dispatch.Facts{Now: dispatchNow, RepoFacts: f, StartFacts: dispatch.StartFacts{Budget: 24,
		Launchers: map[dispatch.Role]int{dispatch.RoleBuilder: 1, dispatch.RoleReviewer: 1}}})
	// The fixer first; #1's review goes on as for any pull request (#3939),
	// but the merge brake still refuses it.
	if len(d.Starts) == 0 || d.Starts[0].Rule != dispatch.RuleFixMain {
		t.Fatalf("starts = %+v, want a fixer for main first", d.Starts)
	}
	if !slices.ContainsFunc(d.Held, func(x dispatch.Hold) bool { return x.Reason == dispatch.HeldFixMainRefused && x.PR == 1 }) {
		t.Fatalf("held %+v: #1 isn't named", d.Held)
	}
}

// #956: the fixer check looks back as far as the dispatcher does
// (dispatch.BudgetWindow), so a fixing builder whose first call-in came
// more than 3 hours after its start still counts as on its way: no CI read
// is spent on its pull request.
func TestFixerOnItsWayLooksBackAsFarAsTheDispatcher(t *testing.T) {
	t.Parallel()

	h := failingHeads(t, 1)
	st := launcher.Start{Repo: "acme/app", ID: "s-1", Role: launcher.RoleBuilder, Rule: string(dispatch.RuleChanges), PR: 1,
		At:       dispatchNow.Add(-5 * time.Hour),
		CalledIn: dispatchNow.Add(-time.Minute)} // first call-in 4 h 59 min after its start
	h.app.Launch.Store = &fakeLaunchers{saved: map[string]launcher.Launcher{}, starts: []launcher.Start{st}}
	f := h.facts(t)
	if len(f.CIFailing) != 1 || h.read("ci") != 0 {
		t.Fatalf("%+v, %d CI reads; want the head listed with no read", f.CIFailing, h.read("ci"))
	}
}

// #895: a pull request whose task has the question label gets no fixer;
// the label is read once and reused, and when it can't ever be read no
// fixer starts.
func TestRepoFactsQuestionLabelHoldsFixers(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.pulls = []string{agentPull(1, "h1", -time.Hour), agentPull(2, "h2", -time.Hour)}
		h.bodies[1], h.bodies[2] = "Closes #11", "Closes #12"
		h.perms["rev"] = "write"
		h.notes[1] = "[" + note("rev", verdictNote("h1", "Request changes"), -time.Hour, false) + "]"
		h.notes[2] = "[" + note("rev", verdictNote("h2", "Request changes"), -time.Hour, false) + "]"
		h.issues = []string{`{"number":11,"title":"Asked","body":"Paths: x/**","labels":[{"name":"Needs-Answer"}]}`}
		h.failing["questions"] = true
	})
	h.app.keepAnswer(answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, false))
	h.app.keepAnswer(answer(2, "h2", github.ChecksPassing, mergerule.ReviewerAgent, false))
	// Never read: fail closed.
	f := h.facts(t)
	if f.QuestionLabel != "needs-answer" || !f.AskedUnread {
		t.Fatalf("question label %q, unread %v: want needs-answer, unread", f.QuestionLabel, f.AskedUnread)
	}
	decide := func(f dispatch.RepoFacts) dispatch.Decision {
		return dispatch.Decide(dispatch.Facts{Now: dispatchNow, RepoFacts: f, StartFacts: dispatch.StartFacts{Budget: 24,
			Launchers: map[dispatch.Role]int{dispatch.RoleBuilder: 1, dispatch.RoleReviewer: 1}}})
	}
	if d := decide(f); len(d.Starts) != 0 {
		t.Fatalf("started %+v while the label couldn't be read", d.Starts)
	}

	h.set(func() { h.failing["questions"] = false })
	f = h.facts(t)
	if f.AskedUnread || !f.Asked["#11"] || f.Asked["#12"] {
		t.Fatalf("asked %v, unread %v: want only #11", f.Asked, f.AskedUnread)
	}
	d := decide(f)
	if len(d.Starts) != 1 || d.Starts[0].PR != 2 {
		t.Fatalf("starts %+v, want only #2's builder (held %+v)", d.Starts, d.Held)
	}
	var held []string
	for _, x := range d.Held {
		held = append(held, x.Why)
	}
	if want := `Waiting for an answer on #11: no builder is started for #1 until the "needs-answer" label is removed from #11.`; !slices.Contains(held, want) {
		t.Fatalf("held %q, want %q", held, want)
	}

	// Reused within the router's task cache time (no webhook came), also
	// when the read would fail now; claim_task reads the same list.
	reads := h.read("questions")
	h.mu.Lock()
	h.failing["questions"] = true
	h.mu.Unlock()
	if f = h.facts(t); !f.Asked["#11"] || f.AskedUnread {
		t.Fatalf("asked %v, unread %v on the cached read", f.Asked, f.AskedUnread)
	}
	if got := h.read("questions"); got != reads {
		t.Fatalf("question label read %d times, then %d: want it reused", reads, got)
	}
	// Later the read fails: the last list still answers.
	h.clock = func() time.Time { return dispatchNow.Add(2 * time.Minute) }
	h.app.Now, h.app.Router.Now = h.clock, h.clock
	if f = h.facts(t); !f.Asked["#11"] || f.AskedUnread {
		t.Fatalf("asked %v, unread %v after a failed read", f.Asked, f.AskedUnread)
	}
	// One failed read, each of its attempts counted.
	if got := h.read("questions"); got != reads+githubtest.Attempts {
		t.Fatalf("question label read %d times, want %d", got, reads+githubtest.Attempts)
	}
}

// #1395: a pull request with no task that carries the question label
// itself (its builder asked a question it can't put on a task) gets no
// builder and no second reviewer; its labels come with the list, so
// nothing more is read. Once the label is removed the usual rules apply.
func TestRepoFactsQuestionLabelOnPull(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	labelled := func(on bool) {
		h.set(func() {
			h.pulls = []string{agentPull(1, "h1", -time.Hour), agentPull(2, "h2", -time.Hour)}
			if on {
				h.pulls[0] = strings.Replace(h.pulls[0], `"user":`, `"labels":[{"name":"Needs-Answer"}],"user":`, 1)
			}
			// No "Closes": the task is the branch.
			h.bodies[1], h.bodies[2] = "", ""
			h.perms["rev"], h.perms["alex"] = "write", "admin"
			h.notes[1] = "[" + note("rev", verdictNote("h1", "Request changes"), -3*time.Hour, false) + "," +
				noteAs("alex", "OWNER", "Question: this needs files I may not change.", -2*time.Hour, false) + "]"
			h.notes[2] = "[" + note("rev", verdictNote("h2", "Request changes"), -3*time.Hour, false) + "]"
		})
	}
	labelled(true)
	h.app.keepAnswer(answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, false))
	h.app.keepAnswer(answer(2, "h2", github.ChecksPassing, mergerule.ReviewerAgent, false))
	f := h.facts(t)
	if !f.AskedPRs[1] || f.AskedPRs[2] || f.QuestionLabel != "needs-answer" {
		t.Fatalf("asked pulls %v, label %q: want only #1, needs-answer", f.AskedPRs, f.QuestionLabel)
	}
	decide := func(f dispatch.RepoFacts) dispatch.Decision {
		var starts []dispatch.Start
		for _, c := range f.ChangesRequested {
			if c.PR == 1 {
				// #1's builder ran and answered with its question.
				starts = append(starts, dispatch.Start{Role: dispatch.RoleBuilder, Rule: dispatch.RuleChanges, PR: 1, ReviewID: c.ReviewID, Task: c.Task,
					At: dispatchNow.Add(-150 * time.Minute), CalledIn: true, LastSeen: dispatchNow.Add(-125 * time.Minute)})
			}
		}
		return dispatch.Decide(dispatch.Facts{Now: dispatchNow, RepoFacts: f, StartFacts: dispatch.StartFacts{Budget: 24,
			Launchers: map[dispatch.Role]int{dispatch.RoleBuilder: 1, dispatch.RoleReviewer: 1}, Starts: starts}})
	}
	d := decide(f)
	for _, s := range d.Starts {
		if s.PR == 1 {
			t.Fatalf("started %+v for #1 while it waits for an answer", s)
		}
	}
	found := false
	for _, x := range d.Held {
		if x.Reason == dispatch.HeldOpenQuestion && x.PR == 1 && x.Task == "#1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("held %+v, want an open_question hold naming #1", d.Held)
	}

	labelled(false)
	if f = h.facts(t); len(f.AskedPRs) != 0 {
		t.Fatalf("asked pulls %v after the label was removed", f.AskedPRs)
	}
	d = decide(f)
	if len(d.Starts) == 0 || d.Starts[0].PR != 1 || d.Starts[0].Role != dispatch.RoleReviewer {
		t.Fatalf("starts %+v, want #1's second reviewer once the label is removed (held %+v)", d.Starts, d.Held)
	}
}

// #1418 item 10: when the router can't read the repository's settings it
// can't say which tasks wait for an answer, nor the label (route.Router.Asked
// answers unread and ""): no fixer starts (fail closed), and the hold names
// the repository's question label, else the default one.
func TestQuestionUnreadWithoutLabelHolds(t *testing.T) {
	t.Parallel()

	f := dispatch.RepoFacts{
		ChangesRequested: []dispatch.ChangeRequest{{PR: 1, Task: "#11", ReviewID: "r5"}},
		CIFailing:        []dispatch.CIFailure{{PR: 2, Head: "h2", Task: "#12"}},
		AskedUnread:      true,
	}
	fillQuestionLabel(&f, "")
	if f.QuestionLabel != config.DefaultQuestionLabel {
		t.Fatalf("label %q, want the default", f.QuestionLabel)
	}
	d := dispatch.Decide(dispatch.Facts{Now: dispatchNow, RepoFacts: f, StartFacts: dispatch.StartFacts{Budget: 24,
		Launchers: map[dispatch.Role]int{dispatch.RoleBuilder: 1, dispatch.RoleReviewer: 1}}})
	if len(d.Starts) != 0 {
		t.Fatalf("started %+v while the question label couldn't be read", d.Starts)
	}
	if len(d.Held) == 0 || !strings.Contains(d.Held[0].Why, `"needs-answer"`) {
		t.Errorf("held %+v", d.Held)
	}

	// The repository's own label names the hold; read lists change nothing.
	g := dispatch.RepoFacts{AskedUnread: true}
	if fillQuestionLabel(&g, "question"); g.QuestionLabel != "question" {
		t.Errorf("label %q, want the repository's", g.QuestionLabel)
	}
	g = dispatch.RepoFacts{}
	if fillQuestionLabel(&g, "question"); g.QuestionLabel != "" {
		t.Errorf("nothing asked, but label %q", g.QuestionLabel)
	}
}

// #1939: a fixing builder that called in a minute ago is on its way until
// its run sends its final report (Ended); then it isn't, even when the
// starts by head (which don't carry the end) return it too, and a start
// read both ways counts as one try.
func TestFixerOnItsWayEndedStart(t *testing.T) {
	t.Parallel()

	fail := dispatch.CIFailure{PR: 1, Head: "h1"}
	for _, c := range []struct {
		name   string
		rule   dispatch.Rule
		ended  bool
		byHead bool
		want   bool
	}{
		{"ci_failing, not ended", dispatch.RuleCIFailing, false, false, true},
		{"changes, not ended", dispatch.RuleChanges, false, false, true},
		{"ci_failing, ended", dispatch.RuleCIFailing, true, false, false},
		{"changes, ended", dispatch.RuleChanges, true, false, false},
		{"ci_failing, ended, also read by head without its end", dispatch.RuleCIFailing, true, true, false},
		{"changes, ended, also read by head without its end", dispatch.RuleChanges, true, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			app := newDispatchHost(t).app
			st := launcher.Start{Repo: "acme/app", ID: "s-1", Role: launcher.RoleBuilder, Rule: string(c.rule), PR: 1, Head: "h1",
				At: dispatchNow.Add(-10 * time.Minute), CalledIn: dispatchNow.Add(-time.Minute), Result: launcher.ResultSent}
			if c.ended {
				st.Ended = dispatchNow.Add(-30 * time.Second)
			}
			fake := &fakeLaunchers{saved: map[string]launcher.Launcher{}, starts: []launcher.Start{st}}
			app.Launch.Store = fake
			if c.byHead {
				app.Launch.Store = endlessHeadStarts{fake}
			}
			if got := app.fixerOnItsWay(context.Background(), "acme/app", []dispatch.CIFailure{fail}, nil)(fail); got != c.want {
				t.Fatalf("on its way: %v, want %v", got, c.want)
			}
		})
	}
}

// #2620: a fixer that called in 6 minutes ago and holds no claim is no
// longer on its way (the dispatcher counts it for IdleGrace only), and one
// holding a claim still is, as the dispatcher counts them.
func TestFixerOnItsWayIdleGrace(t *testing.T) {
	t.Parallel()

	fail := dispatch.CIFailure{PR: 1, Head: "h1"}
	for _, c := range []struct {
		name     string
		rule     dispatch.Rule
		claiming map[string]bool
		want     bool
	}{
		{"changes, no claim", dispatch.RuleChanges, nil, false},
		{"ci_failing, no claim", dispatch.RuleCIFailing, nil, false},
		{"changes, claim held", dispatch.RuleChanges, map[string]bool{"s-1a": true}, true},
		{"ci_failing, claim held", dispatch.RuleCIFailing, map[string]bool{"s-1a": true}, true},
		{"changes, another start's claim", dispatch.RuleChanges, map[string]bool{"s-2b": true}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			app := newDispatchHost(t).app
			st := launcher.Start{Repo: "acme/app", ID: "s-1A", Role: launcher.RoleBuilder, Rule: string(c.rule), PR: 1, Head: "h1",
				At: dispatchNow.Add(-7 * time.Minute), CalledIn: dispatchNow.Add(-6 * time.Minute), Result: launcher.ResultSent}
			// The dispatcher agrees: past IdleGrace, before CallInWindow.
			if dispatch.StartRunning(dispatch.Start{Role: dispatch.RoleBuilder, At: st.At, LastSeen: st.CalledIn}, dispatchNow) {
				t.Fatal("dispatcher still counts a builder idle 6 minutes with no claim")
			}
			app.Launch.Store = &fakeLaunchers{saved: map[string]launcher.Launcher{}, starts: []launcher.Start{st}}
			if got := app.fixerOnItsWay(context.Background(), "acme/app", []dispatch.CIFailure{fail}, c.claiming)(fail); got != c.want {
				t.Fatalf("on its way: %v, want %v", got, c.want)
			}
		})
	}
}

// Rule 3b's facts: the planner setting and its daily limit come from the
// settings in force, and the questions waiting (an issue with the question
// label and a "Question:" comment from an account with write access) are
// read only while the planner is on. Questions that can't be read are said
// to be unread, so nothing starts for them.
func TestRepoFactsPlannerQuestions(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() {
		h.issues = []string{`{"number":11,"title":"Asked","body":"Paths: x/**","labels":[{"name":"needs-answer"}]}`}
		h.notes[11] = "[" + note("boss", "Question: which way?", -time.Hour, false) + "]"
		h.perms["boss"] = "write"
	})
	// Off by default: nothing is read for the planner.
	f := h.facts(t)
	if f.PlannerLevel != "off" || len(f.Questions) != 0 || f.QuestionsUnread || h.read("comments") != 0 {
		t.Fatalf("planner %q, questions %+v, unread %v, %d comment reads: want it off and nothing read", f.PlannerLevel, f.Questions, f.QuestionsUnread, h.read("comments"))
	}

	h.app.Router.Config.Planner, h.app.Router.Config.PlannerDaily = "questions", 3
	f = h.facts(t)
	if f.PlannerLevel != "questions" || f.PlannerDaily != 3 || f.QuestionsUnread {
		t.Fatalf("planner %q, daily %d, unread %v", f.PlannerLevel, f.PlannerDaily, f.QuestionsUnread)
	}
	if len(f.Questions) != 1 || f.Questions[0].Ref != "#11" || !f.Questions[0].At.Equal(dispatchNow.Add(-time.Hour)) {
		t.Fatalf("questions = %+v, want #11 an hour ago", f.Questions)
	}

	// A planner setting Mergepace can't read counts as off.
	h.app.Router.Config.Planner = "sometimes"
	if f = h.facts(t); f.PlannerLevel != "off" {
		t.Fatalf("planner %q, want off", f.PlannerLevel)
	}
}

// A read of the questions that fails is unread (fail closed), never none.
func TestRepoFactsPlannerQuestionsUnread(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.set(func() { h.failing["questions"] = true })
	h.app.Router.Config.Planner = "questions"
	f := h.facts(t)
	if !f.QuestionsUnread || len(f.Questions) != 0 {
		t.Fatalf("questions %+v, unread %v: want unread", f.Questions, f.QuestionsUnread)
	}
}

// Rule 7a's facts: the improver setting comes from the settings in force;
// while it is on, the facts say when it last started (a start the launcher
// refused doesn't count) and when a pull request last merged. Off reads
// nothing; no database, or starts that can't be read, are unread (fail
// closed).
func TestRepoFactsImprover(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	f := h.facts(t)
	if f.ImproverLevel != "off" || f.ImproverUnread || !f.ImproverLast.IsZero() || !f.ImproverMergedAt.IsZero() {
		t.Fatalf("off by default: %+v", f)
	}

	// On, but no database to read the start records from: unread.
	h.app.Router.Config.Improver, h.app.Router.Config.ImproverDaily = "every_6h", 2
	h.app.Events.Add(events.Event{Repo: "acme/app", Kind: events.PRMerged, PR: 10, At: dispatchNow.Add(-2 * time.Hour)})
	if f = h.facts(t); f.ImproverLevel != "every_6h" || f.ImproverDaily != 2 || !f.ImproverUnread {
		t.Fatalf("no database: level %q, daily %d, unread %v", f.ImproverLevel, f.ImproverDaily, f.ImproverUnread)
	}

	starts := []launcher.Start{
		{Repo: "acme/app", ID: "s-1", Role: launcher.RoleImprover, Rule: string(dispatch.RuleImprover), At: dispatchNow.Add(-30 * time.Hour)},
		{Repo: "acme/app", ID: "s-2", Role: launcher.RoleImprover, Rule: string(dispatch.RuleImprover), At: dispatchNow.Add(-8 * time.Hour)},
		{Repo: "acme/app", ID: "s-3", Role: launcher.RoleImprover, Rule: string(dispatch.RuleImprover), At: dispatchNow.Add(-time.Hour), Result: launcher.ResultFailed},
		{Repo: "acme/app", ID: "s-4", Role: launcher.RoleBuilder, Rule: string(dispatch.RuleNewWork), At: dispatchNow.Add(-time.Hour)},
	}
	h.app.Launch.Store = &fakeLaunchers{saved: map[string]launcher.Launcher{}, starts: starts}
	f = h.facts(t)
	if f.ImproverUnread || !f.ImproverLast.Equal(dispatchNow.Add(-8*time.Hour)) || !f.ImproverMergedAt.Equal(dispatchNow.Add(-2*time.Hour)) {
		t.Fatalf("last start %v, merged %v, unread %v: want 8 h and 2 h ago", f.ImproverLast, f.ImproverMergedAt, f.ImproverUnread)
	}

	// A setting Mergepace can't read counts as off.
	h.app.Router.Config.Improver = "hourly"
	if f = h.facts(t); f.ImproverLevel != "off" || !f.ImproverLast.IsZero() {
		t.Fatalf("level %q: want off", f.ImproverLevel)
	}

	// Starts that can't be read: unread, so none starts.
	h.app.Router.Config.Improver = "daily"
	h.app.Launch.Store = startsDown{&agentLaunchersDB{fakeLaunchers: &fakeLaunchers{saved: map[string]launcher.Launcher{}}}}
	if f = h.facts(t); !f.ImproverUnread {
		t.Fatalf("starts down: want unread, got %+v", f)
	}
}

// The first caller's request ends mid-read while a second one waits: the
// second gets the real list, not "unread".
func TestPlannerListsFirstCallerCancelled(t *testing.T) {
	t.Parallel()

	p := &plannerLists{}
	started, release := make(chan struct{}), make(chan struct{})
	var ctxErr error
	read := func(ctx context.Context, _ string) ([]route.Question, bool) {
		close(started)
		<-release
		ctxErr = ctx.Err()
		return []route.Question{{Ref: "#1"}}, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan bool)
	go func() {
		_, unread := p.join(ctx, "questions", "acme/app", read)
		first <- unread
	}()
	<-started
	second := make(chan []route.Question)
	go func() {
		list, unread := p.join(context.Background(), "questions", "acme/app", read)
		if unread {
			t.Error("second caller got unread")
		}
		second <- list
	}()
	for p.joinersOf("questions", "acme/app") == 0 {
		runtime.Gosched()
	}
	cancel()
	if !<-first {
		t.Error("cancelled first caller should get unread")
	}
	close(release)
	if list := <-second; len(list) != 1 {
		t.Fatalf("second caller: %v, want the real list", list)
	}
	if ctxErr != nil {
		t.Errorf("the read's ctx ended with the first caller: %v", ctxErr)
	}
}

// #3855: a conflicted (or main-moved) pull request whose own task is held
// still needs a fixer, so it goes on the waiting list. The older pull
// request's fixer then gets its claim although a glob in it matches the
// newer one's other files; without the entry the newer one held them.
func TestFilesHeldListsConflictsWhoseTaskIsHeld(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	h.people = true
	h.app.Router.Config.Agents.Authors = []string{"alex"}
	h.set(func() {
		pull := func(n int, head string) string {
			return strings.Replace(agentPull(n, head, -time.Hour), `"user":{"login":"alex"}`, fmt.Sprintf(`"user":{"login":"alex"},"body":"Closes #1%d"`, n), 1)
		}
		h.pulls = []string{pull(1, "h1"), pull(2, "h2")}
		h.files = map[int]string{
			1: `[{"filename":"internal/web/server.go"},{"filename":"internal/web/team_test.go"}]`,
			2: `[{"filename":"internal/web/server.go"},{"filename":"internal/web/merge_test.go"},{"filename":"internal/web/mergeby.go"}]`,
		}
	})
	ctx := context.Background()
	claim := func() string {
		res, err := h.app.Router.Claim(ctx, "acme/app", "octo/builder-1", "#11", []string{"internal/web/server.go", "internal/web/*_test.go"})
		if err != nil {
			t.Fatal(err)
		}
		return res.Status
	}
	// Nothing listed: the newer pull request holds its files.
	if got := claim(); got != route.Conflict {
		t.Fatalf("before the list: claim %s, want %s", got, route.Conflict)
	}
	facts := dispatch.RepoFacts{
		ChangesRequested: []dispatch.ChangeRequest{{PR: 1}},
		Conflicts:        []dispatch.Conflict{{PR: 2, Moved: true, TaskHeld: true}},
	}
	h.app.filesHeld(ctx, "acme/app", facts)
	if got := claim(); got != route.Assigned {
		t.Fatalf("with #2 listed although its task is held: claim %s, want %s", got, route.Assigned)
	}
}

// fixWaits is a route.PRWaitStore in memory holding saved waits.
type fixWaits struct {
	mu   sync.Mutex
	rows []route.PRWait
}

func (w *fixWaits) SaveTaskWait(_ context.Context, _, task string, pr int, file string, at time.Time, _ time.Duration, _ int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rows = append(w.rows, route.PRWait{Task: task, PR: pr, File: file, SavedAt: at})
	return nil
}

func (w *fixWaits) TaskWaits(context.Context, string, int) ([]route.PRWait, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.rows), nil
}

func (w *fixWaits) EndTaskWaits(_ context.Context, _ string, pr int, before time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rows = slices.DeleteFunc(w.rows, func(r route.PRWait) bool { return r.PR == pr && r.SavedAt.Before(before) })
	return nil
}

func (w *fixWaits) EndTaskReservations(context.Context, string, string, []string, time.Time) error {
	return nil
}

// #4032: a fix whose builder claim_task would refuse because its task
// waits for another open pull request (add_files' saved wait, #3522) is
// held: three dispatcher runs within a minute start nothing and say what
// it waits for; once that pull request closes, one run starts one builder.
func TestFixWaitingForPullRequestStartsNoBuilder(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	w := &fixWaits{rows: []route.PRWait{{Task: "#12", PR: 2, File: "docs/a.md", SavedAt: dispatchNow.Add(-2 * time.Hour)}}}
	h.app.Router.PRWaits = w
	h.set(func() {
		h.pulls = []string{agentPull(1, "h1", -time.Hour), agentPull(2, "h2", -time.Hour)}
		h.files = map[int]string{1: `[{"filename":"internal/store/store.go"}]`, 2: `[{"filename":"docs/a.md"}]`}
		h.reviews[1] = `[{"state":"CHANGES_REQUESTED","commit_id":"h1","user":{"login":"rev"},"submitted_at":"` + dts(-time.Hour) + `"}]`
		h.bodies[1] = "Closes #12"
	})
	decide := func(f dispatch.RepoFacts, at time.Time) dispatch.Decision {
		return dispatch.Decide(dispatch.Facts{Now: at, RepoFacts: f, StartFacts: dispatch.StartFacts{Budget: 24,
			Launchers:     map[dispatch.Role]int{dispatch.RoleBuilder: 1, dispatch.RoleReviewer: 1},
			LauncherTiers: map[dispatch.Role]map[dispatch.Tier]int{dispatch.RoleBuilder: {dispatch.TierStrong: 1}}}})
	}
	for i := range 3 {
		f := h.facts(t)
		if len(f.ChangesRequested) != 1 || f.FilesHeld[1] != "PR #2" {
			t.Fatalf("run %d: changes %+v held %v, want #1 held by PR #2", i+1, f.ChangesRequested, f.FilesHeld)
		}
		d := decide(f, dispatchNow.Add(time.Duration(i)*20*time.Second))
		for _, s := range d.Starts {
			if s.PR == 1 {
				t.Fatalf("run %d started %+v for #1 while it waits for #2", i+1, s)
			}
		}
		var why []string
		for _, x := range d.Held {
			why = append(why, x.Why)
		}
		if !strings.Contains(strings.Join(why, "\n"), "Waiting for PR #2: it holds files #1 changes") {
			t.Fatalf("run %d: held %q, want #1 waiting for PR #2", i+1, why)
		}
	}
	// A principle sending #1 back asks the same question (its fixer is a
	// builder too).
	if held, _ := h.app.filesHeld(context.Background(), "acme/app", dispatch.RepoFacts{SendBack: []dispatch.SendBack{{PR: 1, Task: "#12"}}}); held[1] != "PR #2" {
		t.Fatalf("sent back: held %v, want #1 held by PR #2", held)
	}

	// #2 closes: the next run starts one builder for #1.
	h.set(func() { h.pulls = []string{agentPull(1, "h1", -time.Hour)} })
	f := h.facts(t)
	if len(f.FilesHeld) != 0 || len(f.FilesUnread) != 0 {
		t.Fatalf("after #2 closed: held %v unread %v", f.FilesHeld, f.FilesUnread)
	}
	d := decide(f, dispatchNow.Add(time.Minute))
	n := 0
	for _, s := range d.Starts {
		if s.PR == 1 {
			n++
			if s.Rule != dispatch.RuleChanges {
				t.Errorf("start %+v, want a builder for #1's requested changes", s)
			}
		}
	}
	if n != 1 {
		t.Fatalf("after #2 closed: starts %+v (held %+v), want one builder for #1", d.Starts, d.Held)
	}
}
