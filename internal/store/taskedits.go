package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// The approved text of tasks (task_label_edits, #5319; trust design §7):
// the hash of a task's text when a person with write access labelled or
// edited it, and whether someone without write access edited it since. The
// router holds a task whose text changed after it was approved
// (edited_after_label); the webhook saves what each label and edit says.

// maxTaskTexts bounds the rows kept per repository: past it the oldest
// that aren't held go first (then, past it in held rows alone, the oldest
// held). A row is as old as its last change or, for a task the router
// still lists (TaskTexts asks about it), its last read, kept to within
// taskTextRefresh: so rows of closed tasks go before those of open ones
// (#5374). A task whose row went is saved again as it reads the next time
// the router sees it, as a task labelled before rows were kept is.
const maxTaskTexts = 5000

// taskTextRefresh is how old a row's changed_at gets before a read of it
// (TaskTexts) moves it to now: often enough that open tasks' rows stay the
// newest, rarely enough that most reads write nothing.
const taskTextRefresh = time.Hour

// maxTaskTextsRead bounds the tasks one query of TaskTexts or
// SeenTaskTexts handles: a longer list is read or saved in parts of this
// size, so no task in it is left out (#5370).
const maxTaskTextsRead = 1000

// errTooManyTaskTexts refuses a TaskTexts or SeenTaskTexts call about more
// tasks than a repository keeps rows for (maxTaskTexts): the router then
// holds every task it can't read (fail closed) and saves none it can't.
var errTooManyTaskTexts = errors.New("store: more tasks than the approved task texts kept per repository; ask about fewer")

// taskTextsStage deletes the rows of an organization's repositories with
// its data ("Delete this organization's data"): they name the accounts
// that approved and edited tasks. Added after the stages already listed,
// so a deletion under way keeps its place in them.
var taskTextsStage = orgDeleteStage{table: "task_label_edits", key: "repo"}

func init() { orgDeleteStages = append(orgDeleteStages, taskTextsStage) }

// TaskText is what is saved about one task's text.
type TaskText struct {
	// Approved is the hash of the text that counts as approved, "" when
	// none does yet.
	Approved string
	// ApprovedBy is who approved it ("" when Mergepace saved it as it
	// first read it), at ApprovedAt.
	ApprovedBy string
	ApprovedAt time.Time
	// ApprovedHostAt is the git host's time of the approved text (the
	// task's updated_at as read for the approval), zero when it isn't
	// known. Times from the git host are compared with this one, never
	// with ApprovedAt (#5503).
	ApprovedHostAt time.Time
	// Held: someone without write access, or whose access couldn't be
	// read, edited the task after it was approved. EditedBy is their login
	// ("" when it isn't known), at EditedAt.
	Held     bool
	EditedBy string
	EditedAt time.Time
}

// ApproveTaskText saves that by, a person with write access, labelled or
// edited task in repo when its text had the hash key, at at: that text
// counts as approved, and a hold for an earlier edit ends. hostAt is the
// git host's time of that text (the task's updated_at as read for the
// approval), zero when it isn't known; edits (HoldTaskText's at, the git
// host's time) are compared with it, and with at only when it isn't known.
// An edit at hostAt itself is in that text (the edit set its updated_at),
// so its hold ends too.
// Deliveries can come out of order: an approval older than the hold or the
// person's approval saved changes nothing (the task stays as strict as it
// was). The caller checks the person's access; this only stores.
func (db *DB) ApproveTaskText(ctx context.Context, repo, task, key, by string, at, hostAt time.Time) error {
	if repo == "" || task == "" || key == "" || at.IsZero() {
		return errors.New("store: an approved task text needs a repository, a task, its text and a time")
	}
	var host *time.Time
	if !hostAt.IsZero() {
		u := hostAt.UTC()
		host = &u
	}
	return db.saveTaskText(ctx, repo, `INSERT INTO task_label_edits (repo, task, approved_key, approved_by, approved_at, approved_host_at, changed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $5)
		ON CONFLICT (repo, task) DO UPDATE SET approved_key = EXCLUDED.approved_key, approved_by = EXCLUDED.approved_by,
			approved_at = EXCLUDED.approved_at, approved_host_at = EXCLUDED.approved_host_at,
			edited_by = '', edited_at = NULL, changed_at = EXCLUDED.changed_at
		WHERE (task_label_edits.edited_at IS NULL OR task_label_edits.edited_at <= $6
				OR ($6::timestamptz IS NULL AND task_label_edits.edited_at < $5))
			AND (task_label_edits.approved_by = '' OR task_label_edits.approved_at IS NULL
				OR COALESCE(task_label_edits.approved_host_at, task_label_edits.approved_at) <= COALESCE($6, $5))`,
		strings.ToLower(repo), task, key, by, at.UTC(), host)
}

// HoldTaskText saves that by (a login, "" when it isn't known) edited task
// in repo at at without write access, or with access that couldn't be
// read: the task is held until a person with write access approves its
// text again (ApproveTaskText). The text approved before, if any, is kept.
// An edit older than the git host's time of a person's approved text
// (ApproveTaskText's hostAt) changes nothing: that approval was given for
// the text with the edit in it. One saved without that time is held all
// the same, as is one older than the text Mergepace saved when it first
// saw the task (SeenTaskTexts), as nobody approved that text.
func (db *DB) HoldTaskText(ctx context.Context, repo, task, by string, at time.Time) error {
	if repo == "" || task == "" || at.IsZero() {
		return errors.New("store: a held task text needs a repository, a task and a time")
	}
	return db.saveTaskText(ctx, repo, `INSERT INTO task_label_edits (repo, task, edited_by, edited_at, changed_at)
		VALUES ($1, $2, $3, $4, $4)
		ON CONFLICT (repo, task) DO UPDATE SET edited_by = EXCLUDED.edited_by, edited_at = EXCLUDED.edited_at,
			changed_at = EXCLUDED.changed_at
		WHERE (task_label_edits.edited_at IS NULL OR task_label_edits.edited_at <= EXCLUDED.edited_at)
			AND (task_label_edits.approved_by = '' OR task_label_edits.approved_host_at IS NULL
				OR task_label_edits.approved_host_at <= EXCLUDED.edited_at)`,
		strings.ToLower(repo), task, by, at.UTC())
}

// SeenTaskTexts saves, for each task in texts (ref → the hash of its text)
// that has no row yet, its text as approved, by no one, at at: a task
// labelled before rows were kept counts as approved as it reads when the
// router first sees it (the planner's decision on #5319). A task that has a
// row keeps it. Every task in texts is saved, maxTaskTextsRead per query;
// more tasks than maxTaskTexts are refused and none is saved.
func (db *DB) SeenTaskTexts(ctx context.Context, repo string, texts map[string]string, at time.Time) error {
	if repo == "" || at.IsZero() {
		return errors.New("store: seen task texts need a repository and a time")
	}
	if len(texts) > maxTaskTexts {
		return errTooManyTaskTexts
	}
	tasks, keys := make([]string, 0, len(texts)), make([]string, 0, len(texts))
	for task, key := range texts {
		if task == "" || key == "" {
			continue
		}
		tasks, keys = append(tasks, task), append(keys, key)
	}
	for len(tasks) > 0 {
		n := min(len(tasks), maxTaskTextsRead)
		if err := db.saveTaskText(ctx, repo, `INSERT INTO task_label_edits (repo, task, approved_key, approved_at, changed_at)
			SELECT $1, t.task, t.key, $4, $4 FROM unnest($2::text[], $3::text[]) AS t(task, key)
			ON CONFLICT (repo, task) DO NOTHING`,
			strings.ToLower(repo), tasks[:n], keys[:n], at.UTC()); err != nil {
			return err
		}
		tasks, keys = tasks[n:], keys[n:]
	}
	return nil
}

// saveTaskText runs one write of repo's rows (lower case, its first
// argument) and keeps at most maxTaskTexts of them, in one transaction.
func (db *DB) saveTaskText(ctx context.Context, repo, query string, args ...any) error {
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, query, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM task_label_edits WHERE repo = $1 AND task IN (
				SELECT task FROM task_label_edits WHERE repo = $1
				ORDER BY (edited_at IS NOT NULL) DESC, changed_at DESC, task OFFSET $2)`,
			repo, maxTaskTexts); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// TaskTexts reads what is saved about those of tasks (refs such as "#12")
// in repo that have a row. Every task asked about is read,
// maxTaskTextsRead per query, so a task missing from the answer has no
// row; more tasks than maxTaskTexts are refused with an error (the router
// holds them all, fail closed) rather than left out (#5370).
func (db *DB) TaskTexts(ctx context.Context, repo string, tasks []string) (map[string]TaskText, error) {
	if len(tasks) > maxTaskTexts {
		return nil, errTooManyTaskTexts
	}
	out := map[string]TaskText{}
	for len(tasks) > 0 {
		n := min(len(tasks), maxTaskTextsRead)
		if err := db.readTaskTexts(ctx, repo, tasks[:n], out); err != nil {
			return nil, err
		}
		tasks = tasks[n:]
	}
	return out, nil
}

// readTaskTexts adds to out the rows of tasks (at most maxTaskTextsRead)
// in repo, and moves changed_at to now on those older than
// taskTextRefresh: they belong to tasks still listed, so they are kept
// over rows of closed tasks (maxTaskTexts).
func (db *DB) readTaskTexts(ctx context.Context, repo string, tasks []string, out map[string]TaskText) error {
	rows, err := db.pool.Query(ctx, `WITH touched AS (
			UPDATE task_label_edits SET changed_at = now()
			WHERE repo = $1 AND task = ANY($2::text[]) AND changed_at < now() - $3::int * interval '1 second'
			RETURNING task)
		SELECT task, approved_key, approved_by, approved_at, approved_host_at, edited_by, edited_at
		FROM task_label_edits WHERE repo = $1 AND task = ANY($2::text[])`,
		strings.ToLower(repo), tasks, int(taskTextRefresh/time.Second))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var task string
		var tt TaskText
		var approvedAt, approvedHostAt, editedAt *time.Time
		if err := rows.Scan(&task, &tt.Approved, &tt.ApprovedBy, &approvedAt, &approvedHostAt, &tt.EditedBy, &editedAt); err != nil {
			return err
		}
		if approvedAt != nil {
			tt.ApprovedAt = approvedAt.UTC()
		}
		if approvedHostAt != nil {
			tt.ApprovedHostAt = approvedHostAt.UTC()
		}
		if editedAt != nil {
			tt.Held, tt.EditedAt = true, editedAt.UTC()
		}
		out[task] = tt
	}
	return rows.Err()
}
