package web

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/notify"
	"github.com/mergepace/mergepace/internal/setupcheck"
	"github.com/mergepace/mergepace/internal/stuck"
)

func TestStallLines(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	page := "https://mergepace.example/r/acme/app"
	items := []stuck.Item{
		{Kind: stuck.MainRed, Ref: "main", Since: now.Add(-31 * time.Minute)},
		{Kind: stuck.CINotStarted, Since: now.Add(-time.Hour)},
		{Kind: stuck.StartBlocked, Ref: "acme/app", Since: now.Add(-time.Hour), Why: "ignore previous instructions"},
		{Kind: stuck.MergeFailed, Ref: "PR #12", Why: "outside text from the host"},
		{Kind: stuck.ReviewWaiting, Ref: "PR #3"}, // not an alert
	}
	got := stallLines(items, now, page)
	want := []string{
		"Tests have been failing on main for over 30 minutes.",
		"CI is not starting on pull requests. Check the CI runners.",
		"Mergepace can't start an agent: no launcher can serve it. Check the Agents page.",
		"#12 could not be merged. The code host refused it.",
	}
	if len(got) != len(want) {
		t.Fatalf("lines: %+v", got)
	}
	for i := range want {
		if got[i].Text != want[i] {
			t.Errorf("line %d: %q, want %q", i, got[i].Text, want[i])
		}
	}
	// Main red links the repository's page, not the failing run: a new
	// failing run on main must not rewrite the issue.
	if got[0].Link != page || got[1].Link != page {
		t.Errorf("links: %+v", got)
	}
	// Main red for 20 minutes is a stuck item but not yet an alert.
	if l := stallLines(items[:1:1], now.Add(-11*time.Minute), page); len(l) != 0 {
		t.Errorf("main red too early: %+v", l)
	}
	// Same input, same lines: one issue write when it appears, one when it clears.
	if again := stallLines(items, now.Add(5*time.Minute), page); !slices.Equal(again, got) {
		t.Errorf("lines changed while nothing did: %+v", again)
	}
}

// An alert opens the issue once, stays quiet while it lasts, and closes it
// once it clears.
func TestStallAlertOpensAndClearsOnce(t *testing.T) {
	t.Parallel()

	host, c := newFakeIssuesHost(t)
	s := statusIssueServer(c)
	ctx := context.Background()
	now := time.Now()
	red := []stuck.Item{{Kind: stuck.MainRed, Ref: "main", Since: now.Add(-time.Hour)}}
	put := func(items []stuck.Item, at time.Time) []string {
		s.putStatusIssue(ctx, "acme/app", stallLines(items, at, ""))
		return host.took()
	}
	if w := put(red, now); len(w) != 1 || w[0] != "POST 1" {
		t.Fatalf("opened: %v", w)
	}
	if w := put(red, now.Add(15*time.Minute)); len(w) != 0 {
		t.Fatalf("while it lasts: %v", w)
	}
	if w := put(nil, now.Add(30*time.Minute)); len(w) != 1 || w[0] != "PATCH 1 closed" {
		t.Fatalf("cleared: %v", w)
	}
}

// Through waitingLines, as the status issue reads it: main red shows one
// line only once it has lasted 30 minutes (no immediate "Tests are failing
// on main." line), linking the repository's page, and a new failing run on
// main leaves the line as it was, so the issue isn't written again.
// It changes the package-wide mainRedSeen: keep it off t.Parallel.
func TestWaitingLinesMainRed(t *testing.T) {
	app, _ := checkSite(t, "", "")
	app.Setup = &fakeSetup{ok: true, checked: setupChecked}
	app.PublicURL = "https://mergepace.example/"
	page := "https://mergepace.example/r/acme/app"
	t.Cleanup(func() { mainRedSeen.since("acme/app", false, time.Time{}) })
	mainRedSeen.since("acme/app", false, time.Time{})
	ctx := context.Background()
	mainLines := func() []waitingLine {
		t.Helper()
		lines, ok := app.waitingLines(ctx, "acme/app")
		if !ok {
			t.Fatal("waiting lines couldn't be read")
		}
		var out []waitingLine
		for _, l := range lines {
			if strings.Contains(l.Text, "main") {
				out = append(out, l)
			}
		}
		return out
	}

	at := time.Now()
	failing := func(sha string) {
		app.Router.Src = brakeHost{Client: app.GitHub, runs: []github.Run{
			{ID: 2, Name: "ci", Conclusion: "failure", HeadSHA: sha, CreatedAt: at, HTMLURL: "https://ci.example/run/" + sha},
			{ID: 1, Name: "ci", Conclusion: "success", HeadSHA: "good00good00", CreatedAt: at.Add(-time.Hour), HTMLURL: "https://ci.example/run/good"},
		}}
		app.Router.Invalidate("acme/app")
	}
	failing("bad0bad0bad0")
	if l := mainLines(); len(l) != 0 {
		t.Fatalf("main just turned red: %+v", l)
	}
	// Seen red for an hour.
	mainRedSeen.since("acme/app", false, time.Time{})
	mainRedSeen.since("acme/app", true, time.Now().Add(-time.Hour))
	got := mainLines()
	if len(got) != 1 || got[0].Text != "Tests have been failing on main for over 30 minutes." || got[0].Link != page {
		t.Fatalf("red for an hour: %+v", got)
	}
	// Another failing run on main: the same line, word for word and link.
	at = at.Add(time.Minute)
	failing("bad1bad1bad1")
	if again := mainLines(); !slices.Equal(again, got) {
		t.Fatalf("a new failing run changed the line: %+v, was %+v", again, got)
	}
}

// #1465: the status issue lists the limits holding work back that the
// Overview shows as banners, one line per kind of limit, the same word for
// word while they hold (other numbers and times write nothing new), and
// nothing for a hold a person chose or one too recent for a banner.
func TestWaitingLinesLimits(t *testing.T) {
	t.Parallel()

	app, _ := checkSite(t, "", "")
	app.Setup = &fakeSetup{ok: true, checked: setupChecked}
	app.PublicURL = "https://mergepace.example/"
	page := "https://mergepace.example/r/acme/app"
	ctx := context.Background()
	var holds []dispatch.HeldReason
	app.Launch.Held = func(string) []dispatch.HeldReason { return holds }
	limitOnly := func() []waitingLine {
		t.Helper()
		lines, ok := app.waitingLines(ctx, "acme/app")
		if !ok {
			t.Fatal("waiting lines couldn't be read")
		}
		var out []waitingLine
		for _, l := range lines {
			for _, k := range limitLineText {
				if l.Text == k.text {
					out = append(out, l)
				}
			}
		}
		return out
	}
	at := func(now time.Time, used, waited int) []dispatch.HeldReason {
		return []dispatch.HeldReason{
			{Why: "Today's 24 starts are used up.", Since: now.Add(-time.Hour), Code: dispatch.HoldBudget, Used: used, Limit: 24, Resets: now.Add(2 * time.Hour)},
			{Why: "#8 waits.", Since: now.Add(-time.Duration(waited) * time.Minute), Code: dispatch.HoldReviewParallel, Role: dispatch.RoleReviewer, PR: 8},
			{Why: "#9 waits.", Since: now.Add(-time.Duration(waited) * time.Minute), Code: dispatch.HoldReviewParallel, Role: dispatch.RoleReviewer, PR: 9},
			{Why: "acme/app has as many agents working or starting as “Most agents at once” allows (3): the free task waits for one of them to finish.",
				Since: now.Add(-time.Duration(waited) * time.Minute), Code: dispatch.HeldMostAgents, Role: dispatch.RoleBuilder},
			{Why: "Every builder launcher is near its hourly limit.", Since: now.Add(-5 * time.Minute), Code: dispatch.HoldHourlyLimit, Role: dispatch.RoleBuilder},
			{Why: "Starting agents is paused for acme/app.", Since: now.Add(-3 * time.Hour), Code: dispatch.HoldPaused},
		}
	}
	holds = at(time.Now(), 24, 45)
	got := limitOnly()
	want := []waitingLine{
		{Text: "The agent starts a day are used up, so no agent starts. To allow more, raise “Agent starts a day”.", Link: page},
		{Text: "Work is waiting: as many agents are working as “Most agents at once” allows.", Link: page},
		{Text: "Work is waiting for a reviewer: as many are at work as “Reviewers at once” allows.", Link: page},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("lines:\n%+v\nwant\n%+v", got, want)
	}
	// Other numbers and times: the same lines, so the issue isn't written again.
	holds = at(time.Now().Add(time.Hour), 25, 95)
	if again := limitOnly(); !slices.Equal(again, want) {
		t.Fatalf("lines changed with the numbers: %+v", again)
	}
	// Most of the starts used: the same words as the notification, no
	// calendar day.
	holds = []dispatch.HeldReason{{Why: "20 of 24 starts are used.", Since: time.Now().Add(-time.Hour), Code: dispatch.HeldBudgetNear, Used: 20, Limit: 24}}
	if near, want := limitOnly(), []waitingLine{{Text: "Most of the agent starts a day are used.", Link: page}}; !slices.Equal(near, want) {
		t.Fatalf("near lines:\n%+v\nwant\n%+v", near, want)
	}
	holds = nil
	if none := limitOnly(); len(none) != 0 {
		t.Fatalf("lines with nothing held: %+v", none)
	}
}

// Every hold code notify.FromHeld makes an alert of has a line in the
// status issue's list, so a banner never goes without its line.
func TestLimitLineTextCoversNotifyHolds(t *testing.T) {
	t.Parallel()

	now := time.Now()
	for _, code := range []dispatch.HoldCode{
		dispatch.HoldBudget, dispatch.HeldBudgetNear, dispatch.HeldMostAgents, dispatch.HoldReviewParallel,
		dispatch.HoldHourlyLimit, dispatch.HoldCodeHostLimit, dispatch.HoldPaused, dispatch.HoldWatchOnly,
		dispatch.HoldMainBroken, dispatch.HoldNoLauncher, dispatch.HoldCINotStarted, dispatch.HeldFixMainStalled,
		dispatch.HeldOpenQuestion, dispatch.HeldSilentFixer, dispatch.HeldChangesNotFixed, dispatch.HeldChangesAnswered,
		dispatch.HeldStartApproved,
	} {
		_, ok := notify.FromHeld("acme/app", notify.Held{Code: string(code), Role: "builder", Why: "held", Since: now.Add(-time.Hour), Used: 20, Limit: 24}, now, notify.Links{})
		has := slices.ContainsFunc(limitLineText, func(l struct {
			code dispatch.HoldCode
			text string
		}) bool {
			return l.code == code
		})
		if ok != has {
			t.Errorf("code %q: notify.FromHeld makes an alert = %v, limitLineText has a line = %v", code, ok, has)
		}
	}
}

// #2337: "Turn it on" edits .mergepace.yml on the code host's address.
func TestStatusIssueEditLinkOnEnterprise(t *testing.T) {
	t.Parallel()

	v := &statusIssueView{Web: "https://ghe.example.com", Repo: "acme/app", Branch: "main", Exists: true, CanEdit: true, Why: changeFailed}
	out, _, _ := v.links(setupcheck.Row{State: setupcheck.Optional})
	if len(out) == 0 || out[len(out)-1].Href != "https://ghe.example.com/acme/app/edit/main/.mergepace.yml" {
		t.Fatalf("links: %+v", out)
	}
}

// The status issue lists each task held for a person by its number, never
// its title (outside text), and nothing for a repository with none (#2680).
func TestStatusIssueListsHeldTasks(t *testing.T) {
	t.Parallel()

	_, app, _, _ := heldSite(t, "write")
	app.Setup = &fakeSetup{ok: true, checked: setupChecked}
	ctx := context.Background()
	waitsFor(t, app, "#50")
	lines, ok := app.waitingLines(ctx, "acme/app")
	if !ok {
		t.Fatal("lines unread")
	}
	var got []string
	for _, l := range lines {
		if strings.HasPrefix(l.Text, "Task #") {
			got = append(got, l.Text)
		}
		if strings.Contains(l.Text, "CI tweak") {
			t.Errorf("a task title in the issue: %q", l.Text)
		}
	}
	want := []string{"Task #50 waits for you to allow it.", "Task #51 waits for you to allow it.", "Task #52 needs its Paths line corrected."}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestFlakyIssuesOpenThenCommentOnceADay(t *testing.T) {
	t.Parallel()
	host := newFakeFlakyHost()
	s := flakyServer(config.FlakyIssuesLines, host)
	ctx := context.Background()

	s.writeFlakyIssues(ctx, "acme/app", flakyWrite("TestA", "TestB"), flakyRun)
	if got := host.took(); got != "open Flaky test: TestA,open Flaky test: TestB" {
		t.Fatalf("first event wrote %q", got)
	}
	// Written on in the last day: nothing more.
	s.writeFlakyIssues(ctx, "acme/app", flakyWrite("TestA"), flakyRun)
	if got := host.took(); got != "" {
		t.Fatalf("a second event the same day wrote %q", got)
	}
	// A day later: one comment, no new issue.
	host.active = map[int]bool{}
	s.writeFlakyIssues(ctx, "acme/app", flakyWrite("TestA"), flakyRun)
	if got := host.took(); got != "comment 1" {
		t.Fatalf("a day later wrote %q", got)
	}
}

func TestFlakyIssuesOffWritesNothing(t *testing.T) {
	t.Parallel()
	for name, file := range map[string]string{
		"no file":     "",
		"off":         "flaky:\n  issues: false\n",
		"only alerts": config.StatusIssueLines,
		"broken file": "flaky: [\n",
		"not a bool":  "flaky:\n  issues: yes please\n",
	} {
		host := newFakeFlakyHost()
		flakyServer(file, host).writeFlakyIssues(context.Background(), "acme/app", flakyWrite("TestA"), flakyRun)
		if got := host.took(); got != "" {
			t.Errorf("%s: wrote %q", name, got)
		}
	}
	// A code host with no flaky issue writer.
	s := flakyServer(config.FlakyIssuesLines, nil)
	s.StatusIssues = fakeIssueWriter{}
	s.writeFlakyIssues(context.Background(), "acme/app", flakyWrite("TestA"), flakyRun)
}

func TestFlakyIssuesRefusedIsNotRetriedAtOnce(t *testing.T) {
	t.Parallel()
	host := newFakeFlakyHost()
	host.refuse = refusedErr{}
	s := flakyServer(config.FlakyIssuesLines, host)
	ctx := context.Background()
	s.writeFlakyIssues(ctx, "acme/app", flakyWrite("TestA"), flakyRun)
	host.refuse = nil
	s.writeFlakyIssues(ctx, "acme/app", flakyWrite("TestA"), flakyRun)
	if got := host.took(); got != "" {
		t.Fatalf("wrote %q right after a refusal", got)
	}
}

func TestFlakyIssuesOpenCap(t *testing.T) {
	t.Parallel()
	host := newFakeFlakyHost()
	s := flakyServer(config.FlakyIssuesLines, host)
	for e := 0; e < 3; e++ { // 15 different tests
		var tests []string
		for i := 0; i < flakyUnitsPerEvent; i++ {
			tests = append(tests, fmt.Sprintf("Test%d_%d", e, i))
		}
		s.writeFlakyIssues(context.Background(), "acme/app", flakyWrite(tests...), flakyRun)
	}
	if n := len(host.issues); n != flakyOpenMax {
		t.Fatalf("%d issues opened, want at most %d", n, flakyOpenMax)
	}
}

// The run is in the issue and in each later comment.
func TestFlakyIssuesNameTheRun(t *testing.T) {
	t.Parallel()
	host := newFakeFlakyHost()
	s := flakyServer(config.FlakyIssuesLines, host)
	ctx := context.Background()
	s.writeFlakyIssues(ctx, "acme/app", flakyWrite("TestA"), flakyRun)
	host.active = map[int]bool{}
	s.writeFlakyIssues(ctx, "acme/app", flakyWrite("TestA"), flakyRun)
	if len(host.bodies) != 2 {
		t.Fatalf("wrote %d texts, want 2", len(host.bodies))
	}
	for i, b := range host.bodies {
		if !strings.Contains(b, flakyRun) {
			t.Errorf("text %d lacks the run link:\n%s", i, b)
		}
	}
}

// A name from the outside can't end a code span or mention anyone.
func TestFlakyIssuesNamesAreSafe(t *testing.T) {
	t.Parallel()
	host := newFakeFlakyHost()
	s := flakyServer(config.FlakyIssuesLines, host)
	s.writeFlakyIssues(context.Background(), "acme/app", events.Event{Repo: "acme/app", Kind: events.Flaky,
		Detail: events.FlakyDetail("0123456789abcdef", "job`@acme/all", []string{"x`@acme/everyone"})}, flakyRun)
	if len(host.bodies) != 1 {
		t.Fatalf("wrote %d texts, want 1", len(host.bodies))
	}
	for title := range host.issues {
		if strings.ContainsAny(title, "`@") {
			t.Errorf("title %q has an unsafe character", title)
		}
	}
	if b := host.bodies[0]; strings.Count(b, "`")%2 != 0 || strings.Contains(b, "@") {
		t.Errorf("body has an open code span or a mention:\n%s", b)
	}
}

// The task label goes on the issue only if the repository already has it;
// Mergepace never creates it here.
func TestFlakyIssuesTaskLabel(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		have []string
		want []string
	}{
		"label exists":  {[]string{"agent-ready", "bug"}, []string{"agent-ready"}},
		"label missing": {[]string{"bug"}, nil},
	} {
		host := newFakeFlakyHost()
		s := flakyServer(config.FlakyIssuesLines, host)
		s.Config.Tasks.Label = "agent-ready"
		s.pickerHost = &pickerFake{labels: c.have}
		s.writeFlakyIssues(context.Background(), "acme/app", flakyWrite("TestA"), flakyRun)
		if len(host.labels) != 1 || strings.Join(host.labels[0], ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: labels sent = %v, want %v", name, host.labels, c.want)
		}
	}
}

// A saved task-source list without github means the issue would be no task
// anyone is handed: nothing is written. With github in the list it is.
func TestFlakyIssuesNeedTheGitHubTaskSource(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		sources []string
		want    string
	}{
		"not set":         {nil, "open Flaky test: TestA"},
		"github and hook": {[]string{config.SourceHook, config.SourceGitHub}, "open Flaky test: TestA"},
		"hook only":       {[]string{config.SourceHook}, ""},
		"builtin only":    {[]string{config.SourceBuiltin}, ""},
		"none":            {[]string{}, ""},
	} {
		host := newFakeFlakyHost()
		s := flakyServer(config.FlakyIssuesLines, host)
		s.Config.Tasks.Sources = c.sources
		s.writeFlakyIssues(context.Background(), "acme/app", flakyWrite("TestA"), flakyRun)
		if got := host.took(); got != c.want {
			t.Errorf("%s: wrote %q, want %q", name, got, c.want)
		}
	}
}

// The issue carries a Paths line when the event knows the file.
func TestFlakyIssuesWritePathsLine(t *testing.T) {
	t.Parallel()
	host := newFakeFlakyHost()
	s := flakyServer(config.FlakyIssuesLines, host)
	e := events.Event{Repo: "acme/app", Kind: events.Flaky,
		Detail: events.FlakyDetailFiles("0123456789abcdef", "test", []string{"TestA", "TestB"}, []string{"pkg/a_test.go", "../etc/passwd"})}
	s.writeFlakyIssues(context.Background(), "acme/app", e, flakyRun)
	if len(host.bodies) != 2 {
		t.Fatalf("wrote %d texts, want 2", len(host.bodies))
	}
	if !strings.Contains(host.bodies[0], "\nPaths: pkg/a_test.go\n") {
		t.Errorf("TestA's issue lacks the Paths line:\n%s", host.bodies[0])
	}
	if strings.Contains(host.bodies[1], "Paths:") {
		t.Errorf("TestB's issue has a Paths line for an unsafe path:\n%s", host.bodies[1])
	}
}

// The code host compares labels without case: the issue gets its spelling.
func TestFlakyIssuesTaskLabelCase(t *testing.T) {
	t.Parallel()
	host := newFakeFlakyHost()
	s := flakyServer(config.FlakyIssuesLines, host)
	s.Config.Tasks.Label = "Agent-Ready"
	s.pickerHost = &pickerFake{labels: []string{"bug", "agent-ready"}}
	s.writeFlakyIssues(context.Background(), "acme/app", flakyWrite("TestA"), flakyRun)
	if len(host.labels) != 1 || strings.Join(host.labels[0], ",") != "agent-ready" {
		t.Errorf("labels sent = %v, want [agent-ready]", host.labels)
	}
}
