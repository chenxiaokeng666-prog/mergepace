package events

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/lease"
)

// ClaimPaths keeps a claim's paths one per line, or "**" (every file) when
// they can't all be kept (#1634, fail closed).
func TestClaimPaths(t *testing.T) {
	t.Parallel()
	many := make([]string, MaxClaimPaths+1)
	for i := range many {
		many[i] = fmt.Sprintf("f%d.go", i)
	}
	for _, c := range []struct {
		name  string
		paths []string
		want  PathList
	}{
		{"kept", []string{"web/app.go", "docs/**"}, "web/app.go\ndocs/**"},
		{"none", nil, AllPaths},
		{"too many", many, AllPaths},
		{"most", many[:MaxClaimPaths], PathList(strings.Join(many[:MaxClaimPaths], "\n"))},
		{"too long", []string{strings.Repeat("a", maxClaimPath+1)}, AllPaths},
		{"empty one", []string{"web/app.go", ""}, AllPaths},
		{"line break", []string{"web/app.go\nother.go"}, AllPaths},
	} {
		if got := ClaimPaths(c.paths); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if got := ClaimPaths([]string{"a.go", "b/"}).List(); len(got) != 2 || got[0] != "a.go" || got[1] != "b/" {
		t.Errorf("List: %q", got)
	}
	if PathList("").List() != nil {
		t.Error("an empty PathList lists something")
	}
}

// Covers reads a claim's paths as claims clash: the same file, a folder
// holding it, a pattern matching it; no paths cover everything.
func TestCovers(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		paths []string
		file  string
		want  bool
	}{
		{nil, "web/app.go", true},
		{[]string{"web/app.go"}, "web/app.go", true},
		{[]string{"web"}, "web/app.go", true},
		{[]string{"web/"}, "web/sub/app.go", true},
		{[]string{"web"}, "webapp.go", false},
		{[]string{"web/*.go"}, "web/app.go", true},
		{[]string{"web/*.go"}, "web/sub/app.go", false},
		{[]string{"web/**"}, "web/sub/app.go", true},
		{[]string{"**"}, "README", true},
		{[]string{"docs/**/*.md"}, "docs/a/b.md", true},
		{[]string{"", " "}, "web/app.go", false},
		{[]string{"api", "web"}, "web/app.go", true},
	} {
		if got := Covers(c.paths, c.file); got != c.want {
			t.Errorf("Covers(%q, %q) = %v, want %v", c.paths, c.file, got, c.want)
		}
	}
	if !CoversAny([]string{"web"}, []string{"api/x.go", "web/a.go"}) || CoversAny([]string{"web"}, []string{"api/x.go"}) || CoversAny([]string{"web"}, nil) {
		t.Error("CoversAny")
	}
}

// Covers and lease.Overlap (how claims clash) agree on every file with an
// extension; on a path with none, which lease.Overlap guesses is a folder,
// Covers reads it as a file and finds no more than lease.Overlap does, so
// a claim it finds always clashes with one on that file (#1991).
func TestCoversAgreesWithOverlap(t *testing.T) {
	t.Parallel()
	claims := []string{"web", "web/", "web/app.go", "web/*.go", "web/**", "**", "*.go", "docs/**/*.md",
		"Makefile", "a/b/*.go", "a", "a/b", "internal/**/x_test.go", "internal/*/templates/*.html"}
	files := []string{"web/app.go", "web/sub/x.go", "webapp.go", "Makefile", "README", "a", "a/b", "a/b/c.go", "a/c.go",
		"docs/x/y.md", "docs/y.md", "internal/x/y/x_test.go", "internal/web/templates/merge.html"}
	for _, c := range claims {
		for _, f := range files {
			covers, overlap := Covers([]string{c}, f), lease.Overlap(c, f)
			ext := strings.Contains(f[strings.LastIndex(f, "/")+1:], ".")
			if ext && covers != overlap {
				t.Errorf("%q on %q: Covers %v, lease.Overlap %v", c, f, covers, overlap)
			}
			if covers && !overlap {
				t.Errorf("%q on %q: Covers finds a claim that doesn't clash", c, f)
			}
		}
	}
}

// ActiveClaims keeps the claims active at some time in the window: granted
// by its end and not ended (by the same agent, in any case, and task)
// before its start.
func TestActiveClaims(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	ev := func(kind, agent, task string, m int) Event {
		return Event{At: at(m), Kind: kind, Agent: agent, Task: task}
	}
	list := []Event{
		ev(ClaimGranted, "b1", "#1", 0), ev(ClaimReleased, "B1 ", "#1", 5), // ended before the window
		ev(ClaimGranted, "b2", "#2", 0), ev(ClaimExpired, "b2", "#2", 15), // ends in it
		ev(ClaimGranted, "b3", "#3", 0),                               // never ends
		ev(ClaimDone, "b4", "#4", 1), ev(ClaimGranted, "b4", "#4", 2), // an earlier end: not this claim's
		ev(ClaimGranted, "b5", "#5", 30),                                                                       // after the window
		ev(ClaimGranted, "b6", "#6", 0), ev(ClaimReleased, "other", "#6", 3), ev(ClaimReleased, "b6", "#7", 3), // ends of other claims
		ev(PROpened, "b7", "#7", 0),
		ev(ClaimGranted, "b8", "#8", 2), ev(ClaimReleased, "b8", "#8", 2), // ends at the grant's own time: ended
		ev(ClaimGranted, "  b9", "#9", 0), ev(ClaimDone, "b9 ", "#9", 4), // names match once trimmed: ended
		ev(ClaimGranted, "b10", "#10", 0), ev(ClaimReleased, "b 10", "#10", 4), // inner space: another agent's end
	}
	var got []string
	for _, e := range ActiveClaims(list, at(10), at(20)) {
		got = append(got, e.Agent)
	}
	if want := "b2 b3 b4 b6 b10"; strings.Join(got, " ") != want {
		t.Errorf("active %q, want %q", got, want)
	}
	if ActiveClaims(nil, at(0), at(1)) != nil {
		t.Error("no events, some claims")
	}
}

// Many grants and ends are read once each, not each against all (#1991).
func TestActiveClaimsMany(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	var list []Event
	for i := 0; i < 20000; i++ {
		task := fmt.Sprintf("#%d", i)
		list = append(list, Event{At: t0, Kind: ClaimGranted, Agent: "b", Task: task})
		if i%2 == 0 {
			list = append(list, Event{At: t0.Add(time.Minute), Kind: ClaimReleased, Agent: "b", Task: task})
		}
	}
	if got := len(ActiveClaims(list, t0.Add(time.Hour), t0.Add(2*time.Hour))); got != 10000 {
		t.Errorf("%d active, want 10000", got)
	}
}

// Without a claim reader (no database), ClaimsOn says so apart from a
// failed read: trying again can't help (#1991).
func TestClaimsOnNoReader(t *testing.T) {
	t.Parallel()
	_, err := (&Log{}).ClaimsOn(context.Background(), "acme/app", []string{"a.go"}, time.Now(), time.Now())
	if !errors.Is(err, ErrNoSavedClaims) || !errors.Is(err, ErrClaimHistory) {
		t.Errorf("no reader: %v", err)
	}
}

// A claim_paths_added event keeps the files added (#2749), as a
// claim_granted event keeps its claim's; other kinds keep none.
func TestPathsKeptOnClaimEvents(t *testing.T) {
	t.Parallel()
	l := &Log{}
	paths := ClaimPaths([]string{"web/a_test.go", "docs/a.md"})
	for _, kind := range []string{ClaimGranted, ClaimPathsAdded, PROpened} {
		l.Add(Event{Repo: "acme/app", Kind: kind, Task: "#5", Paths: paths})
	}
	for _, e := range l.Recent("acme/app", 10) {
		want := paths
		if e.Kind == PROpened {
			want = ""
		}
		if e.Paths != want {
			t.Errorf("%s keeps %q, want %q", e.Kind, e.Paths, want)
		}
	}
}
