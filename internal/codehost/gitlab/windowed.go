package gitlab

import (
	"context"
	"errors"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
)

// This file is the history reads replay makes (codehost.Windowed): the
// changes open in a stretch of time and the pipelines created in it. Like
// every read they fail closed. A window with more than one list reads
// (the client's cap) is an error, never a shortened answer, so history is
// never quietly missing.

var _ codehost.Windowed = (*Adapter)(nil)

// errWindowTooBig is what a window answers when GitLab has more in it than
// one call reads.
var errWindowTooBig = errors.New("There is too much history in that stretch of time to read at once: ask for a shorter one")

// errNoEnd is a merge request GitLab calls closed or merged without saying
// when, so whether it was open in the window can't be told.
var errNoEnd = errors.New("GitLab didn't say when a merge request closed: try again later")

func windowQuery(from, to time.Time, kv ...string) string {
	return query(append(kv,
		"updated_after", from.UTC().Format(time.RFC3339),
		"created_before", to.UTC().Format(time.RFC3339),
		"per_page", pageSize)...)
}

// ChangesBetween lists the merge requests open at some point in [from, to):
// created before to and not closed or merged before from. GitLab filters on
// created and updated times; closed_at and merged_at are checked here.
func (a *Adapter) ChangesBetween(ctx context.Context, repoID string, from, to time.Time) ([]codehost.Change, error) {
	p, ok := projectPath(repoID, "/merge_requests"+windowQuery(from, to, "state", "all", "order_by", "created_at", "sort", "asc"))
	if !ok {
		return nil, codehost.ErrNotFound
	}
	page, err := list[mergeRequest](ctx, a, p)
	if err != nil {
		return nil, err
	}
	if page.More {
		return nil, errWindowTooBig
	}
	out := make([]codehost.Change, 0, len(page.Items))
	for _, m := range page.Items {
		if m.IID <= 0 || !m.CreatedAt.Before(to) {
			continue
		}
		c := m.change(a)
		if c.State != codehost.ChangeOpen {
			end := c.Closed
			if m.MergedAt != nil {
				end = c.Merged
			}
			if end.IsZero() {
				return nil, errNoEnd
			}
			if end.Before(from) {
				continue
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// RunsBetween lists the pipelines created in [from, to) on branch, or on
// every branch when it is "". A pipeline is updated no earlier than it was
// created, so GitLab's updated_after never hides one; created_at is the
// check that counts.
func (a *Adapter) RunsBetween(ctx context.Context, repoID, branch string, from, to time.Time) ([]codehost.Run, error) {
	kv := []string{"order_by", "id", "sort", "asc"}
	if branch != "" {
		kv = append(kv, "ref", branch)
	}
	p, ok := projectPath(repoID, "/pipelines"+windowQuery(from, to, kv...))
	if !ok {
		return nil, codehost.ErrNotFound
	}
	page, err := list[pipeline](ctx, a, p)
	if err != nil {
		return nil, err
	}
	if page.More {
		return nil, errWindowTooBig
	}
	out := make([]codehost.Run, 0, len(page.Items))
	for _, pl := range page.Items {
		if pl.ID <= 0 || pl.CreatedAt.Before(from) || !pl.CreatedAt.Before(to) || (branch != "" && pl.Ref != branch) {
			continue
		}
		out = append(out, pl.run(a))
	}
	return out, nil
}
