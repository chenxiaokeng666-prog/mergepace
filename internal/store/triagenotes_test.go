package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/testdb"
)

// #5597: a note is kept per issue of a repository (any case), read back by
// another copy of the store; a second note of the same issue is refused
// and the first stays; one out of bounds keeps nothing, and the error
// holds none of its text; past 1,000 for a repository the oldest go, and
// another repository's notes are untouched.
func TestTriageNotes(t *testing.T) {
	t.Parallel()
	url := testdb.Fresh(t, SchemaKey(), buildTemplate)
	db := openTest(t, url)
	other := openTest(t, url) // a second server copy on the same database
	ctx := context.Background()
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	const summary = "The login page crashes when the name has an accent: zebra-quartz-41."
	good := TriageNote{Repo: "Acme/App", Issue: 12, Summary: summary, Kind: "bug",
		Files: []string{"web/login.go"}, StartID: "s-00000000f1", At: t0}

	tooMany := make([]string, TriageNoteFilesMax+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("f%d.go", i)
	}
	for name, change := range map[string]func(*TriageNote){
		"no repository":           func(n *TriageNote) { n.Repo = "" },
		"no issue":                func(n *TriageNote) { n.Issue = 0 },
		"no summary":              func(n *TriageNote) { n.Summary = "" },
		"a summary too long":      func(n *TriageNote) { n.Summary = strings.Repeat("é", TriageNoteSummaryMax+1) },
		"a summary not UTF-8":     func(n *TriageNote) { n.Summary = "a\xffb" },
		"another kind":            func(n *TriageNote) { n.Kind = "Bug" },
		"a duplicate of nothing":  func(n *TriageNote) { n.Kind = "duplicate" },
		"a duplicate of itself":   func(n *TriageNote) { n.Kind, n.DuplicateOf = "duplicate", 12 },
		"a bug naming another":    func(n *TriageNote) { n.DuplicateOf = 3 },
		"too many files":          func(n *TriageNote) { n.Files = tooMany },
		"an empty file":           func(n *TriageNote) { n.Files = []string{""} },
		"a file too long":         func(n *TriageNote) { n.Files = []string{strings.Repeat("a", TriageNoteFileMax+1)} },
		"no time":                 func(n *TriageNote) { n.At = time.Time{} },
		"a start ID far too long": func(n *TriageNote) { n.StartID = strings.Repeat("s", 101) },
	} {
		bad := good
		change(&bad)
		err := db.SaveTriageNote(ctx, bad)
		if err == nil {
			t.Fatalf("%s: saved", name)
		}
		if strings.Contains(err.Error(), "zebra") {
			t.Errorf("%s: the error holds the note's text: %v", name, err)
		}
	}
	if got, err := db.TriageNotes(ctx, "acme/app"); err != nil || len(got) != 0 {
		t.Fatalf("refused notes kept: %+v %v", got, err)
	}

	if err := db.SaveTriageNote(ctx, good); err != nil {
		t.Fatal(err)
	}
	second := good
	second.Repo, second.Summary, second.Kind, second.DuplicateOf = "acme/APP", "Same as #3.", "duplicate", 3
	if err := other.SaveTriageNote(ctx, second); !errors.Is(err, ErrTriageNoteExists) {
		t.Fatalf("a second note of the same issue: %v, want ErrTriageNoteExists", err)
	}
	got, err := other.TriageNotes(ctx, "ACME/app")
	if err != nil || len(got) != 1 {
		t.Fatalf("read by another copy: %+v %v", got, err)
	}
	n := got[0]
	if n.Repo != "acme/app" || n.Issue != 12 || n.Summary != summary || n.Kind != "bug" || n.DuplicateOf != 0 ||
		len(n.Files) != 1 || n.Files[0] != "web/login.go" || n.StartID != "s-00000000f1" || !n.At.Equal(t0) || !n.DismissedAt.IsZero() {
		t.Fatalf("kept: %+v", n)
	}
	dup := TriageNote{Repo: "acme/app", Issue: 13, Summary: "Same as #12.", Kind: "duplicate", DuplicateOf: 12, At: t0.Add(time.Second)}
	if err := db.SaveTriageNote(ctx, dup); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.TriageNotes(ctx, "acme/app"); len(got) != 2 || got[0].Issue != 13 || got[0].DuplicateOf != 12 || got[0].Files == nil {
		t.Fatalf("the duplicate's note: %+v", got)
	}

	// The cap: past 1,000 in a repository the oldest go; another
	// repository's stay. The bulk goes in at once, older than the two
	// above, so the cap is crossed by the saves that follow.
	if err := db.SaveTriageNote(ctx, TriageNote{Repo: "acme/other", Issue: 1, Summary: "s", Kind: "question", At: t0.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO triage_notes (repo, issue, summary, kind, at)
		SELECT 'acme/app', 100 + g, 's', 'question', $1::timestamptz - g * interval '1 second'
		FROM generate_series(1, $2::int) g`, t0, TriageNotesMax-2); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if err := db.SaveTriageNote(ctx, TriageNote{Repo: "acme/app", Issue: 10000 + i, Summary: "s", Kind: "feature", At: t0.Add(time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	got, err = db.TriageNotes(ctx, "acme/app")
	if err != nil || len(got) != TriageNotesMax {
		t.Fatalf("after %d notes: %d kept, %v; want %d", TriageNotesMax+2, len(got), err, TriageNotesMax)
	}
	// The two oldest of the bulk (issues 100+998 and 100+997) went.
	if newest, oldest := got[0].Issue, got[len(got)-1].Issue; newest != 10002 || oldest != 100+TriageNotesMax-4 {
		t.Errorf("kept %d to %d, want 10002 to %d", newest, oldest, 100+TriageNotesMax-4)
	}
	if got, err := db.TriageNotes(ctx, "acme/other"); err != nil || len(got) != 1 {
		t.Errorf("another repository's notes: %d, %v", len(got), err)
	}
}

// #5833: a note waits for a person until it is dismissed (for everyone,
// once, with who), or its issue closes or gets the task label as the
// issue events said, saved before or after the note; an older event
// changes nothing, one whose label can't be told keeps the saved one, and
// a press of Add the task label counts until a newer event says otherwise.
func TestTriageNotesWaiting(t *testing.T) {
	t.Parallel()
	url := testdb.Fresh(t, SchemaKey(), buildTemplate)
	db := openTest(t, url)
	other := openTest(t, url)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for i := 1; i <= 5; i++ {
		if err := db.SaveTriageNote(ctx, TriageNote{Repo: "acme/app", Issue: i, Summary: "s", Kind: "bug", At: t0.Add(time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	waiting := func(want ...int) {
		t.Helper()
		got, total, err := other.TriageNotesWaiting(ctx, "Acme/App", 3)
		if err != nil {
			t.Fatal(err)
		}
		var issues []int
		for _, n := range got {
			issues = append(issues, n.Issue)
		}
		if total != len(want) || fmt.Sprint(issues) != fmt.Sprint(want[:min(3, len(want))]) {
			t.Fatalf("waiting: %v of %d, want %v", issues, total, want)
		}
	}
	waiting(5, 4, 3, 2, 1)

	// Closed before its note came: saved for an issue with no note yet.
	if err := db.NoteTriageIssue(ctx, "acme/app", 6, TriageIssue{Closed: true, LabelKnown: true, At: t0}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTriageNote(ctx, TriageNote{Repo: "acme/app", Issue: 6, Summary: "s", Kind: "bug", At: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	waiting(5, 4, 3, 2, 1)

	// #5 closes; an older delivery saying it is open changes nothing.
	if err := db.NoteTriageIssue(ctx, "ACME/app", 5, TriageIssue{Closed: true, LabelKnown: true, At: t0.Add(2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := db.NoteTriageIssue(ctx, "acme/app", 5, TriageIssue{LabelKnown: true, At: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	waiting(4, 3, 2, 1)

	// #4 gets the task label; an event whose label can't be told keeps it.
	if err := db.NoteTriageIssue(ctx, "acme/app", 4, TriageIssue{Labelled: true, LabelKnown: true, At: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := db.NoteTriageIssue(ctx, "acme/app", 4, TriageIssue{At: t0.Add(2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	waiting(3, 2, 1)

	// #3 labelled by a press, with no event yet; then a newer event that
	// says the label was taken off brings it back.
	if err := db.MarkTriageIssueLabelled(ctx, "acme/app", 3); err != nil {
		t.Fatal(err)
	}
	waiting(2, 1)
	if err := db.NoteTriageIssue(ctx, "acme/app", 3, TriageIssue{LabelKnown: true, At: t0.Add(3 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	waiting(3, 2, 1)

	// OnlyIfNoted: saved for #3 (it has a note), nothing for #50 (none).
	if err := db.NoteTriageIssue(ctx, "acme/app", 3, TriageIssue{Closed: true, OnlyIfNoted: true, At: t0.Add(3*time.Hour + time.Minute)}); err != nil {
		t.Fatal(err)
	}
	waiting(2, 1)
	if err := db.NoteTriageIssue(ctx, "acme/app", 3, TriageIssue{LabelKnown: true, At: t0.Add(3*time.Hour + 2*time.Minute)}); err != nil {
		t.Fatal(err)
	}
	waiting(3, 2, 1)
	if err := db.NoteTriageIssue(ctx, "acme/app", 50, TriageIssue{Closed: true, OnlyIfNoted: true, At: t0}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTriageNote(ctx, TriageNote{Repo: "acme/app", Issue: 50, Summary: "s", Kind: "bug", At: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	waiting(50, 3, 2, 1)
	if err := db.NoteTriageIssue(ctx, "acme/app", 50, TriageIssue{LabelKnown: true, At: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	waiting(50, 3, 2, 1)

	// Dismiss: once, for everyone, with who.
	if ok, err := db.DismissTriageNote(ctx, "Acme/App", 2, "octo", t0.Add(4*time.Hour)); err != nil || !ok {
		t.Fatalf("dismiss: %v %v", ok, err)
	}
	if ok, err := other.DismissTriageNote(ctx, "acme/app", 2, "hubot", t0.Add(5*time.Hour)); err != nil || ok {
		t.Fatalf("dismissed again: %v %v", ok, err)
	}
	if ok, err := db.DismissTriageNote(ctx, "acme/app", 99, "octo", t0); err != nil || ok {
		t.Fatalf("dismissed a note that isn't there: %v %v", ok, err)
	}
	waiting(50, 3, 1)
	all, _ := db.TriageNotes(ctx, "acme/app")
	for _, n := range all {
		if n.Issue == 2 && (n.DismissedBy != "octo" || !n.DismissedAt.Equal(t0.Add(4*time.Hour))) {
			t.Errorf("dismissed: %+v", n)
		}
	}
	if err := db.NoteTriageIssue(ctx, "acme/app", 0, TriageIssue{At: t0}); err == nil {
		t.Error("a state with no issue saved")
	}

	// The cap: past TriageIssuesMax in a repository the least recently
	// changed go, a row only a press set first kept.
	if _, err := db.pool.Exec(ctx, `INSERT INTO triage_issues (repo, issue, closed, at)
		SELECT 'acme/app', 1000 + g, true, $1::timestamptz + g * interval '1 second'
		FROM generate_series(1, $2::int) g`, t0.Add(-24*time.Hour), TriageIssuesMax); err != nil {
		t.Fatal(err)
	}
	if err := db.NoteTriageIssue(ctx, "acme/app", 7, TriageIssue{LabelKnown: true, At: t0.Add(6 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	var n, oldest int
	if err := db.pool.QueryRow(ctx, `SELECT count(*), min(issue) FILTER (WHERE issue > 1000) FROM triage_issues WHERE repo = 'acme/app'`).Scan(&n, &oldest); err != nil || n != TriageIssuesMax || oldest != 1007 {
		t.Fatalf("kept %d issues from #%d, %v; want %d from #1007 (#50 now has a row too)", n, oldest, err, TriageIssuesMax)
	}
	waiting(50, 3, 1) // the newer states stay: #6, #5 and #4 still don't wait
}
