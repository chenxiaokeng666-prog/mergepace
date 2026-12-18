package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// IssueTemplate is one issue template as Mergepace keeps it (#1753): its
// name, its file and the labels it adds. Its text is never kept.
type IssueTemplate struct {
	Name   string   `json:"name"`
	File   string   `json:"file"`
	Labels []string `json:"labels"`
}

// IssueTemplates is what was read of a repository's issue templates: the
// branch and commit they were read at, and Seen, when that commit was
// pushed (or the read started, for a first read).
type IssueTemplates struct {
	Repo      string
	Branch    string
	Commit    string
	Templates []IssueTemplate
	Seen      time.Time
}

// SaveIssueTemplates keeps t as its repository's issue templates, unless
// what is kept was seen later than t (an older read finishing last never
// replaces a newer one); saved says whether t was kept.
func (db *DB) SaveIssueTemplates(ctx context.Context, t IssueTemplates) (saved bool, err error) {
	list := t.Templates
	if list == nil {
		list = []IssueTemplate{}
	}
	b, err := json.Marshal(list)
	if err != nil {
		return false, err
	}
	tag, err := db.pool.Exec(ctx, `INSERT INTO issue_templates (repo, branch, commit_sha, templates, seen_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT ((lower(repo))) DO UPDATE SET repo = EXCLUDED.repo, branch = EXCLUDED.branch, commit_sha = EXCLUDED.commit_sha,
			templates = EXCLUDED.templates, seen_at = EXCLUDED.seen_at
		WHERE issue_templates.seen_at <= EXCLUDED.seen_at`,
		strings.TrimSpace(t.Repo), t.Branch, t.Commit, b, t.Seen.UTC().Truncate(time.Microsecond))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// IssueTemplatesOf reads repo's issue templates (any case of its name); ok
// is false when they were never read.
func (db *DB) IssueTemplatesOf(ctx context.Context, repo string) (IssueTemplates, bool, error) {
	var t IssueTemplates
	var b []byte
	err := db.pool.QueryRow(ctx, `SELECT repo, branch, commit_sha, templates, seen_at FROM issue_templates WHERE lower(repo) = lower($1)`,
		strings.TrimSpace(repo)).Scan(&t.Repo, &t.Branch, &t.Commit, &b, &t.Seen)
	if errors.Is(err, pgx.ErrNoRows) {
		return IssueTemplates{}, false, nil
	}
	if err != nil {
		return IssueTemplates{}, false, err
	}
	if err := json.Unmarshal(b, &t.Templates); err != nil {
		return IssueTemplates{}, false, err
	}
	t.Seen = t.Seen.UTC()
	return t, true, nil
}
