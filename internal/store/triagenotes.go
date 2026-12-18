package store

// Triage notes (#5597, part 3 of #867; docs/design/launch/README.md,
// "A ready-made team", Triage; migration 0166_triage_notes.sql says what
// each column holds): what a triage run sends about the outside issue its
// start names, one note per issue. The summary and files are outside text:
// they are kept as data and never become instructions. The errors here
// never hold a note's text.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Limits of a triage note (the design: one note per issue, up to 2,000
// characters; the cap per repository is the planner's, 2026-12-01).
const (
	// TriageNotesMax is the most notes kept per repository: past it the
	// oldest go (the newest 1,000 stay).
	TriageNotesMax = 1000
	// TriageNoteSummaryMax is the longest summary, in characters.
	TriageNoteSummaryMax = 2000
	// TriageNoteFilesMax is the most files one note names, and
	// TriageNoteFileMax the longest file, in bytes (as a security
	// finding's).
	TriageNoteFilesMax = SecurityFindingFilesMax
	TriageNoteFileMax  = SecurityFindingFileMax
	// triageNoteStartMax bounds a note's start ID.
	triageNoteStartMax = 100
	// triageNotesReadMax is the most notes one read returns.
	triageNotesReadMax = TriageNotesMax
)

// TriageNoteKinds are the kinds a note may guess, in the design's order.
var TriageNoteKinds = []string{"bug", "feature", "question", "duplicate"}

// ValidTriageNoteKind says whether kind is one of TriageNoteKinds, exactly.
func ValidTriageNoteKind(kind string) bool {
	return slices.Contains(TriageNoteKinds, kind)
}

// ErrTriageNoteExists is SaveTriageNote's answer when the issue has a note
// already: one note per issue, and the first stays.
var ErrTriageNoteExists = errors.New("store: this issue has a triage note already")

// TriageNote is the note a triage run sent about one outside issue.
type TriageNote struct {
	// Repo is the repository (kept lower case) and Issue the issue's
	// number.
	Repo  string
	Issue int
	// Summary is the short neutral summary (at most TriageNoteSummaryMax
	// characters): outside text, data only.
	Summary string
	// Kind is one of TriageNoteKinds; DuplicateOf is the issue it may
	// duplicate when Kind is "duplicate", else 0.
	Kind        string
	DuplicateOf int
	// Files are the files it may touch (at most TriageNoteFilesMax).
	Files []string
	// StartID is the triage start that sent it.
	StartID string
	// At is when it was saved; DismissedAt when a person dismissed it
	// (zero until then), and DismissedBy who ("" without sign-in).
	At          time.Time
	DismissedAt time.Time
	DismissedBy string
}

// triageNotesLock is the advisory lock (in a transaction) of one
// repository's notes, so the cap holds when two are saved at once.
const triageNotesLock = `SELECT pg_advisory_xact_lock(hashtextextended('triage_notes:' || $1, 0))`

// check says what is wrong with n, in words that never quote its text;
// "" when it may be kept.
func (n TriageNote) check() string {
	switch {
	case n.Repo == "":
		return "store: a triage note needs a repository"
	case n.Issue <= 0:
		return "store: a triage note needs its issue's number"
	case n.Summary == "" || utf8.RuneCountInString(n.Summary) > TriageNoteSummaryMax || !utf8.ValidString(n.Summary):
		return "store: a triage note's summary must be text of 1 to 2,000 characters"
	case !ValidTriageNoteKind(n.Kind):
		return "store: a triage note's kind must be bug, feature, question or duplicate"
	case n.Kind == "duplicate" && (n.DuplicateOf <= 0 || n.DuplicateOf == n.Issue):
		return "store: a duplicate's triage note needs the other issue's number"
	case n.Kind != "duplicate" && n.DuplicateOf != 0:
		return "store: only a duplicate's triage note names another issue"
	case len(n.Files) > TriageNoteFilesMax:
		return "store: a triage note names too many files"
	case len(n.StartID) > triageNoteStartMax:
		return "store: a triage note's start ID is too long"
	case n.At.IsZero():
		return "store: a triage note needs the time it was saved"
	}
	for _, file := range n.Files {
		if file == "" || len(file) > TriageNoteFileMax || !utf8.ValidString(file) {
			return "store: a triage note's file must be 1 to 300 bytes"
		}
	}
	return ""
}

// SaveTriageNote keeps n, the first note of its issue; past TriageNotesMax
// for its repository the oldest go. A second note of the same issue is
// ErrTriageNoteExists, and one out of bounds is refused: either way
// nothing is kept. The error never holds the note's text.
func (db *DB) SaveTriageNote(ctx context.Context, n TriageNote) error {
	if msg := n.check(); msg != "" {
		return errors.New(msg)
	}
	files := n.Files
	if files == nil {
		files = []string{}
	}
	repo := strings.ToLower(n.Repo)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, triageNotesLock, repo); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO triage_notes (repo, issue, summary, kind, duplicate_of, files, start_id, at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (repo, issue) DO NOTHING`,
		repo, n.Issue, n.Summary, n.Kind, n.DuplicateOf, files, n.StartID, n.At.UTC())
	if err != nil {
		return triageNoteErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrTriageNoteExists
	}
	if _, err := tx.Exec(ctx, `DELETE FROM triage_notes WHERE (repo, issue) IN (
			SELECT repo, issue FROM triage_notes WHERE repo = $1
			ORDER BY at DESC, issue DESC OFFSET $2)`, repo, TriageNotesMax); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// triageNoteErr is err without the note's text: a database error that
// names the failing row's values is cut to its code.
func triageNoteErr(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return errors.New("store: saving a triage note failed (" + pe.Code + ")")
	}
	return err
}

// TriageNotes returns repo's kept notes, newest first (at most
// TriageNotesMax), dismissed ones included.
func (db *DB) TriageNotes(ctx context.Context, repo string) ([]TriageNote, error) {
	rows, err := db.pool.Query(ctx, `SELECT `+triageNoteCols+`, 0
		FROM triage_notes WHERE repo = $1 ORDER BY at DESC, issue DESC LIMIT $2`,
		strings.ToLower(repo), triageNotesReadMax)
	if err != nil {
		return nil, err
	}
	out, _, err := scanTriageNotes(rows)
	return out, err
}

// triageNoteCols are a note's columns, in scanTriageNotes's order.
const triageNoteCols = `repo, issue, summary, kind, duplicate_of, files, start_id, at, dismissed_at, dismissed_by`

// scanTriageNotes reads rows of triageNoteCols followed by a count, and
// closes them; total is the count of the first row (0 with none).
func scanTriageNotes(rows pgx.Rows) (out []TriageNote, total int, err error) {
	defer rows.Close()
	for rows.Next() {
		var n TriageNote
		var dismissed *time.Time
		var count int64
		if err := rows.Scan(&n.Repo, &n.Issue, &n.Summary, &n.Kind, &n.DuplicateOf, &n.Files, &n.StartID, &n.At, &dismissed, &n.DismissedBy, &count); err != nil {
			return nil, 0, err
		}
		if dismissed != nil {
			n.DismissedAt = *dismissed
		}
		if total == 0 {
			total = int(count)
		}
		out = append(out, n)
	}
	return out, total, rows.Err()
}

// Triage notes in Today › Needs you (#5833): a note waits for a person
// until it is dismissed, or its issue closes or gets the task label, as
// the code host's issue events said (TriageIssue, saved before or after
// the note, so an issue closed before its note came still counts).

// TriageIssuesMax is the most issues whose state is kept per repository:
// past it the least recently changed go.
const TriageIssuesMax = 5000

// TriageIssue is what an issue event said about an issue an outside author
// opened. LabelKnown: Labelled could be told (the repository's task label
// was read); when false the saved Labelled is kept. At is the issue's own
// time of that change (its updated_at): an event older than the one saved
// changes nothing. OnlyIfNoted: save it only when the issue already has a
// triage note (its author has write access now, so only a note that was
// saved while they were outside needs its row to leave).
type TriageIssue struct {
	Closed      bool
	Labelled    bool
	LabelKnown  bool
	OnlyIfNoted bool
	At          time.Time
}

// NoteTriageIssue saves what an issue event said about repo's issue, unless
// a newer event was saved already. Past TriageIssuesMax for the repository
// the least recently changed go.
func (db *DB) NoteTriageIssue(ctx context.Context, repo string, issue int, st TriageIssue) error {
	if repo == "" || issue <= 0 || st.At.IsZero() {
		return errors.New("store: an issue's triage state needs a repository, the issue's number and its time")
	}
	repo = strings.ToLower(repo)
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, triageNotesLock, "issues:"+repo); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO triage_issues AS t (repo, issue, closed, labelled, at)
		SELECT $1, $2, $3, $4 AND $5, $6
		WHERE NOT $7 OR EXISTS (SELECT 1 FROM triage_notes WHERE repo = $1 AND issue = $2)
		ON CONFLICT (repo, issue) DO UPDATE SET closed = EXCLUDED.closed,
			labelled = CASE WHEN $5 THEN $4 ELSE t.labelled END, at = EXCLUDED.at
		WHERE t.at IS NULL OR t.at <= EXCLUDED.at`,
		repo, issue, st.Closed, st.Labelled, st.LabelKnown, st.At.UTC(), st.OnlyIfNoted); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM triage_issues WHERE (repo, issue) IN (
			SELECT repo, issue FROM triage_issues WHERE repo = $1
			ORDER BY at DESC NULLS FIRST, issue DESC OFFSET $2)`, repo, TriageIssuesMax); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// MarkTriageIssueLabelled saves that repo's issue got the task label (a
// person's press of "Add the task label"), keeping the time of the last
// event, so the next event still counts.
func (db *DB) MarkTriageIssueLabelled(ctx context.Context, repo string, issue int) error {
	if repo == "" || issue <= 0 {
		return errors.New("store: an issue's triage state needs a repository and the issue's number")
	}
	_, err := db.pool.Exec(ctx, `INSERT INTO triage_issues (repo, issue, labelled) VALUES ($1, $2, true)
		ON CONFLICT (repo, issue) DO UPDATE SET labelled = true`, strings.ToLower(repo), issue)
	return err
}

// DismissTriageNote dismisses the note of repo's issue for everyone, with
// who and when. It reports whether a note waited to be dismissed: false
// when there is none, or it was dismissed already (the first stays).
func (db *DB) DismissTriageNote(ctx context.Context, repo string, issue int, by string, at time.Time) (bool, error) {
	if at.IsZero() {
		return false, errors.New("store: dismissing a triage note needs the time")
	}
	tag, err := db.pool.Exec(ctx, `UPDATE triage_notes SET dismissed_at = $3, dismissed_by = $4
		WHERE repo = $1 AND issue = $2 AND dismissed_at IS NULL`, strings.ToLower(repo), issue, at.UTC(), by)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// TriageNotesWaiting returns repo's notes that wait for a person (not
// dismissed, and their issue neither closed nor labelled as far as the
// events said), newest first, at most limit (1 to TriageNotesMax), and
// how many wait in all.
func (db *DB) TriageNotesWaiting(ctx context.Context, repo string, limit int) ([]TriageNote, int, error) {
	limit = min(max(limit, 1), TriageNotesMax)
	rows, err := db.pool.Query(ctx, `SELECT `+triageNoteColsOf("n")+`, count(*) OVER ()
		FROM triage_notes n LEFT JOIN triage_issues i ON i.repo = n.repo AND i.issue = n.issue
		WHERE n.repo = $1 AND n.dismissed_at IS NULL AND NOT coalesce(i.closed, false) AND NOT coalesce(i.labelled, false)
		ORDER BY n.at DESC, n.issue DESC LIMIT $2`, strings.ToLower(repo), limit)
	if err != nil {
		return nil, 0, err
	}
	return scanTriageNotes(rows)
}

// triageNoteColsOf is triageNoteCols of the table named alias.
func triageNoteColsOf(alias string) string {
	cols := strings.Split(triageNoteCols, ", ")
	for i, c := range cols {
		cols[i] = alias + "." + c
	}
	return strings.Join(cols, ", ")
}
