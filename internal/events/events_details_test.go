package events

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestFlakyDetailRoundTrips(t *testing.T) {
	t.Parallel()
	d := FlakyDetail("0123456789abcdef", "test (race)", []string{"TestA", "TestB/sub"})
	if d != "0123456789ab test (race) :: TestA | TestB/sub" {
		t.Fatalf("detail = %q", d)
	}
	c, job, tests := ParseFlaky(d)
	if c != "0123456789ab" || job != "test (race)" || len(tests) != 2 || tests[1] != "TestB/sub" {
		t.Fatalf("parsed %q %q %v", c, job, tests)
	}
	c, job, tests = ParseFlaky(FlakyDetail("abc", "lint", nil))
	if c != "abc" || job != "lint" || tests != nil {
		t.Fatalf("job only: %q %q %v", c, job, tests)
	}
	long := FlakyDetail("abc", "j", []string{string(make([]byte, 0)) + "T1", repeat("x", 80), repeat("y", 80), repeat("z", 80), repeat("w", 80)})
	if len(long) > 300 {
		t.Fatalf("detail is %d bytes", len(long))
	}
}

func repeat(s string, n int) string {
	out := ""
	for range n {
		out += s
	}
	return out
}

func TestFlakyDetailFiles(t *testing.T) {
	t.Parallel()
	d := FlakyDetailFiles("0123456789abcdef", "test", []string{"TestA", "TestB", "TestC"}, []string{"pkg/a_test.go", "", "../x"})
	if d != "0123456789ab test :: TestA | TestB | TestC @@ pkg/a_test.go |  | " {
		t.Fatalf("detail = %q", d)
	}
	_, job, tests, files := ParseFlakyFiles(d)
	if job != "test" || len(tests) != 3 || len(files) != 3 || files[0] != "pkg/a_test.go" || files[1] != "" || files[2] != "" {
		t.Fatalf("parsed %q %v %v", job, tests, files)
	}
	// Old readers and events with no file are unchanged.
	if _, _, tests := ParseFlaky(d); len(tests) != 3 || tests[2] != "TestC" {
		t.Fatalf("ParseFlaky = %v", tests)
	}
	if d := FlakyDetailFiles("abc", "j", []string{"T"}, []string{"a b"}); d != "abc j :: T" {
		t.Fatalf("an unsafe file was kept: %q", d)
	}
	if _, _, _, files := ParseFlakyFiles("abc j :: T | U"); files != nil {
		t.Fatalf("files = %v", files)
	}
	// An unsafe or miscounted files part is never trusted.
	if _, _, _, files := ParseFlakyFiles("abc j :: T | U @@ ../x"); files != nil {
		t.Fatalf("miscounted files = %v", files)
	}
	if _, _, _, files := ParseFlakyFiles("abc j :: T @@ /etc/passwd"); len(files) != 1 || files[0] != "" {
		t.Fatalf("unsafe file = %v", files)
	}
	long := FlakyDetailFiles("abc", "j", []string{"T1", repeat("x", 80), repeat("y", 80), repeat("z", 80)}, []string{repeat("p", 60), "a.go", "b.go", "c.go"})
	if len(long) > 300 {
		t.Fatalf("detail is %d bytes", len(long))
	}
	if _, _, tests, files := ParseFlakyFiles(long); len(files) != len(tests) {
		t.Fatalf("%d tests, %d files", len(tests), len(files))
	}
}

func TestSafeRepoFile(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"a.go", "internal/web/x_test.go", ".github/ci.yml", "a-b/c_d.e"} {
		if SafeRepoFile(ok) != ok {
			t.Errorf("%q dropped", ok)
		}
	}
	for _, bad := range []string{"", "/a", "a/", "a//b", "./a", "a/./b", "../a", "a/..", "a b", "a\\b", "a:b", "a\nb", "é.go", repeat("a", 201)} {
		if SafeRepoFile(bad) != "" {
			t.Errorf("%q kept", bad)
		}
	}
}

func TestReadStuckSince(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	ev := func(pr int, head string, what StuckWhat, on bool, min int) Event {
		return Event{Repo: "acme/app", Kind: StuckSeen, PR: pr, At: t0.Add(time.Duration(min) * time.Minute), Detail: StuckSeenDetail(head, what, on)}
	}
	// Newest first, as KeptLonger gives them.
	kept := []Event{
		ev(42, "bbb", StuckConflict, true, 50),
		ev(42, "aaa", StuckCIStopped, false, 40),
		ev(42, "aaa", StuckCIStopped, true, 30),
		ev(7, "aaa", StuckAllowed, true, 20),
		ev(42, "aaa", StuckAllowed, true, 10),
		ev(42, "aaa", StuckConflict, true, 5),
	}
	c, ci, al := ReadStuckSince(kept, 42, "aaa")
	if !c.Equal(t0.Add(5*time.Minute)) || !ci.IsZero() || !al.Equal(t0.Add(10*time.Minute)) {
		t.Errorf("head aaa: %v %v %v, want 5 min, none (ended), 10 min", c, ci, al)
	}
	if c, ci, al := ReadStuckSince(kept, 42, "bbb"); !c.Equal(t0.Add(50*time.Minute)) || !ci.IsZero() || !al.IsZero() {
		t.Errorf("head bbb: %v %v %v", c, ci, al)
	}
	if c, ci, al := ReadStuckSince(kept, 42, "ccc"); !c.IsZero() || !ci.IsZero() || !al.IsZero() {
		t.Errorf("a new head: %v %v %v, want none", c, ci, al)
	}
	if !keptLonger[StuckSeen] || !statsOnly[StuckSeen] {
		t.Error("stuck_seen must be kept longer and stats only")
	}
}

// Changes to the own task list carry who made them, the ref and the title
// (one line, cut to fit) and nothing else; they are written to the
// database but never push other events out of Recent.
func TestTaskChangeEvents(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	e := TaskChange("acme/app", TaskAdded, "octo", "LIN-482", "Add\nthe   export", at)
	want := Event{At: at, Repo: "acme/app", Kind: TaskAdded, Agent: "octo", Task: "LIN-482", Detail: "Add the export"}
	if !reflect.DeepEqual(e, want) {
		t.Fatalf("got %+v, want %+v", e, want)
	}
	if got := TaskChange("acme/app", "claim_granted", "octo", "A-1", "x", at).Kind; got != TaskChanged {
		t.Fatalf("unknown kind made %q", got)
	}
	var l Log
	l.Add(Event{At: at, Repo: "acme/app", Kind: CIPassed, PR: 1})
	for i, kind := range []string{TaskAdded, TaskChanged, TaskRemoved, TaskDone} {
		if !statsOnly[kind] || keptLonger[kind] {
			t.Errorf("%s: stats only %v, kept longer %v", kind, statsOnly[kind], keptLonger[kind])
		}
		l.Add(TaskChange("acme/app", kind, "octo", "A-1", strings.Repeat("é", 200), at.Add(time.Duration(i+1)*time.Second)))
	}
	if got := l.Recent("acme/app", 10); len(got) != 1 || got[0].Kind != CIPassed {
		t.Fatalf("Recent = %+v", got)
	}
	pending, _ := l.Pending()
	if len(pending) != 5 || pending[1].Kind != TaskAdded || len(pending[1].Detail) > 300 || !utf8.ValidString(pending[1].Detail) {
		t.Fatalf("pending = %+v", pending)
	}
}

// A proposal event's Detail keeps the ID and the title on one line, cut to
// fit on a rune boundary, and reads back.
func TestProposalDetail(t *testing.T) {
	t.Parallel()
	d := ProposalDetail(42, "Raise  the\nclaim time")
	if d != "42 Raise the claim time" {
		t.Fatalf("detail: %q", d)
	}
	if id, title := ParseProposal(d); id != 42 || title != "Raise the claim time" {
		t.Fatalf("read back: %d %q", id, title)
	}
	long := ProposalDetail(7, strings.Repeat("é", 400))
	if len(long) > 300 || !utf8.ValidString(long) || !strings.HasSuffix(long, "…") {
		t.Fatalf("long detail: %d bytes, valid %v", len(long), utf8.ValidString(long))
	}
	if id, title := ParseProposal("not-a-number title"); id != 0 || title != "not-a-number title" {
		t.Fatalf("unreadable ID: %d %q", id, title)
	}
}

// A start_empty Detail keeps at most 5 skipped tasks, drops anything that
// isn't a number or a short word, and reads back; an old one still reads.
func TestStartEmptyDetail(t *testing.T) {
	t.Parallel()
	var in []StartEmptySkip
	for i := 1; i <= 8; i++ {
		in = append(in, StartEmptySkip{Task: i, Kind: "after", Holder: "t9"})
	}
	in[0] = StartEmptySkip{Task: 1, Kind: "person"}
	in = append([]StartEmptySkip{{Task: 0, Kind: "files"}, {Task: 3, Kind: "files", Holder: "a b"}}, in...) // unreadable: dropped
	d := StartEmptyDetail("light", "after,person", in)
	tier, kinds, got := ParseStartEmpty(d)
	if d != "light after,person 1:person:-,2:after:t9,3:after:t9,4:after:t9,5:after:t9" || tier != "light" || len(kinds) != 2 || len(got) != MaxStartEmptySkips || got[0].Holder != "" || got[1].Holder != "t9" {
		t.Fatalf("detail %q -> %q %v %v", d, tier, kinds, got)
	}
	for _, old := range []string{"light files,after", "- -", ""} {
		if _, _, s := ParseStartEmpty(old); len(s) != 0 {
			t.Fatalf("old %q: %v", old, s)
		}
	}
	if tier, kinds, _ := ParseStartEmpty("- -"); tier != "-" || len(kinds) != 0 {
		t.Fatalf("no skips: %q %v", tier, kinds)
	}
}

// AgentAccepted's Detail reads back as the name, or as a number of agents.
func TestParseAgentAccepted(t *testing.T) {
	t.Parallel()
	if name, n := ParseAgentAccepted(AgentAcceptedDetail("builder-c")); name != "builder-c" || n != 0 {
		t.Errorf("one: %q %d", name, n)
	}
	if name, n := ParseAgentAccepted(AgentsAcceptedDetail(4)); name != "" || n != 4 {
		t.Errorf("several: %q %d", name, n)
	}
	if name, n := ParseAgentAccepted("all x"); name != "all x" || n != 0 {
		t.Errorf("not a number: %q %d", name, n)
	}
}

// A pin moved by a push says what moved, from what to what, and who.
func TestReferenceMovedDetail(t *testing.T) {
	t.Parallel()
	if got := ReferenceMovedDetail("git:acme/handbook:docs", "c1", "c2", "push to protected main by octo"); got != "Moved the pin of git:acme/handbook:docs from c1 to c2: push to protected main by octo." {
		t.Errorf("got %q", got)
	}
	if got := ReferenceMovedDetail("git:acme/handbook:docs", "", "c2", "push to protected main"); got != "Moved the pin of git:acme/handbook:docs from nothing pinned to c2: push to protected main." {
		t.Errorf("nothing pinned before: %q", got)
	}
}

func TestSplitPushBy(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, words, login string }{
		{"push to protected main by octo", "push to protected main", "octo"},
		{"push to protected main", "push to protected main", ""},
	} {
		if w, l := SplitPushBy(c.in); w != c.words || l != c.login {
			t.Errorf("SplitPushBy(%q) = %q, %q; want %q, %q", c.in, w, l, c.words, c.login)
		}
	}
	if slices.Contains(StatsOnly(), ReferenceMoved) {
		t.Error("reference_moved is stats only: it must be shown in the audit")
	}
}

// #5351: a security finding's event holds the repository and the
// severity, and nothing else of the finding.
func TestSecurityFindingEvent(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	got := SecurityFindingEvent("acme/app", "critical", at)
	want := Event{At: at, Repo: "acme/app", Kind: "security_finding", Detail: "critical"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("event %+v, want %+v", got, want)
	}
}
