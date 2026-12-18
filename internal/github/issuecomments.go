package github

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// maxIssueCommentPages is how many pages of 100 comments IssueComments
// reads at most.
const maxIssueCommentPages = 10

// ErrTooManyComments is IssueComments' error for an issue with more
// comments than it reads: the newest may be missing, so it gives no list
// rather than the oldest ones alone.
var ErrTooManyComments = errors.New("this issue has more than 1,000 comments, so Mergepace can't read the newest ones")

// IssueComments lists the comments on issue number (up to 1,000), oldest
// first: by when they were written, as GitHub lists them, and sorted again
// here so callers can rely on it (the newest is at the end). Comments
// written at the same time keep GitHub's order. With every page full there
// may be newer ones: it returns no list and ErrTooManyComments.
func (c *Client) IssueComments(ctx context.Context, owner, name string, number int) ([]Comment, error) {
	var out []Comment
	for page := 1; ; page++ {
		var batch []Comment
		if err := c.get(ctx, fmt.Sprintf("%s/issues/%d/comments?per_page=100&page=%d", repoPath(owner, name), number, page), &batch); err != nil {
			return nil, err
		}
		out = append(out, batch...)
		if len(batch) < 100 {
			break
		}
		if page == maxIssueCommentPages {
			return nil, ErrTooManyComments
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// maxIssueEventPages is how many pages of 100 events LastLabelled reads at
// most.
const maxIssueEventPages = 10

// ErrTooManyEvents is LastLabelled's error for an issue with more events
// than it reads: the newest may be missing, so it gives no answer rather
// than an older one.
var ErrTooManyEvents = errors.New("this issue has more than 1,000 events, so Mergepace can't read the newest ones")

// LabelEvent is a label being added to an issue: who added it and when.
type LabelEvent struct {
	Login string
	At    time.Time
}

// LastLabelled finds, in an issue's events (up to 1,000), the newest time
// label was added to it (compared as GitHub compares label names, ignoring
// case), and by whom. found is false when no event adds it, or when the
// account that added it last is one GitHub no longer knows (no actor):
// then nobody counts as having added it. With every page full the newest
// may be missing: no answer and ErrTooManyEvents.
func (c *Client) LastLabelled(ctx context.Context, owner, name string, number int, label string) (ev LabelEvent, found bool, err error) {
	label = strings.TrimSpace(label)
	for page := 1; ; page++ {
		var batch []struct {
			Event string `json:"event"`
			Actor *struct {
				Login string `json:"login"`
			} `json:"actor"`
			Label *struct {
				Name string `json:"name"`
			} `json:"label"`
			CreatedAt time.Time `json:"created_at"`
		}
		if err := c.get(ctx, fmt.Sprintf("%s/issues/%d/events?per_page=100&page=%d", repoPath(owner, name), number, page), &batch); err != nil {
			return LabelEvent{}, false, err
		}
		for _, e := range batch {
			if e.Event != "labeled" || e.Label == nil || !strings.EqualFold(strings.TrimSpace(e.Label.Name), label) {
				continue
			}
			if found && e.CreatedAt.Before(ev.At) {
				continue // listed out of order: the newer one stands
			}
			ev, found = LabelEvent{At: e.CreatedAt}, true
			if e.Actor != nil {
				ev.Login = strings.TrimSpace(e.Actor.Login)
			}
		}
		if len(batch) < 100 {
			break
		}
		if page == maxIssueEventPages {
			return LabelEvent{}, false, ErrTooManyEvents
		}
	}
	if found && ev.Login == "" {
		return LabelEvent{}, false, nil
	}
	return ev, found, nil
}

// closeWindow is how far apart a pull request's merge and the issue's
// "closed" event may be for the merge to count as what closed the issue:
// GitHub closes the issue in the same moment it merges a pull request that
// says "Fixes #N".
const closeWindow = time.Minute

// MergedLinkedPulls lists when each pull request that closes issue number
// was merged, oldest first. A pull request counts only when it names the
// issue (a cross-reference in its timeline) and the issue was closed by a
// commit at the time it merged: one that only mentions the issue doesn't
// answer it. The timeline doesn't say which keyword a pull request used, so
// what can't be matched doesn't count (fail closed: the question stays
// waiting). Up to 1,000 events; a longer timeline is ErrTooManyEvents, never
// a shorter answer.
func (c *Client) MergedLinkedPulls(ctx context.Context, owner, name string, number int) ([]time.Time, error) {
	var merged, closed []time.Time
	for page := 1; ; page++ {
		var batch []struct {
			Event     string     `json:"event"`
			CommitID  string     `json:"commit_id"`
			CreatedAt *time.Time `json:"created_at"`
			Source    *struct {
				Issue *struct {
					PullRequest *struct {
						MergedAt *time.Time `json:"merged_at"`
					} `json:"pull_request"`
				} `json:"issue"`
			} `json:"source"`
		}
		path := repoPath(owner, name) + fmt.Sprintf("/issues/%d/timeline?per_page=100&page=%d", number, page)
		if err := c.get(ctx, path, &batch); err != nil {
			return nil, err
		}
		for _, e := range batch {
			switch {
			case e.Event == "closed" && e.CommitID != "" && e.CreatedAt != nil && !e.CreatedAt.IsZero():
				closed = append(closed, *e.CreatedAt)
			case e.Event == "cross-referenced" && e.Source != nil && e.Source.Issue != nil && e.Source.Issue.PullRequest != nil:
				if at := e.Source.Issue.PullRequest.MergedAt; at != nil && !at.IsZero() {
					merged = append(merged, *at)
				}
			}
		}
		if len(batch) < 100 {
			break
		}
		if page == maxIssueEventPages {
			return nil, ErrTooManyEvents
		}
	}
	var out []time.Time
	for _, m := range merged {
		for _, cl := range closed {
			if d := cl.Sub(m); d >= -closeWindow && d <= closeWindow {
				out = append(out, m)
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b time.Time) int { return a.Compare(b) })
	return out, nil
}
