package web

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// #1652: a trusted reviewer account that isn't a bot counts (approving, or
// asking for changes) only while it has write access; a bot is matched by
// its login, with no permission lookup.
func TestFactsTrustedAccountNeedsWrite(t *testing.T) {
	t.Parallel()
	review := func(state, login string) string {
		return `[{"state":"` + state + `","commit_id":"abc123","user":{"login":"` + login + `"},"submitted_at":"2026-11-01T10:00:00Z"}]`
	}
	for _, c := range []struct {
		name, login, perm, badPerm string
		reviewers, lookups         string
		asked                      bool
	}{
		{name: "without write access", login: "lead", perm: "read", lookups: "lead"},
		{name: "with write access", login: "lead", perm: "write", reviewers: "lead", lookups: "lead", asked: true},
		{name: "lookup fails", login: "lead", perm: "write", badPerm: "lead", lookups: "lead"},
		{name: "a bot", login: "coderabbitai[bot]", perm: "read", reviewers: "coderabbitai[bot]", asked: true},
	} {
		for _, state := range []string{"APPROVED", "CHANGES_REQUESTED"} {
			_, app, h := mergeSite(t)
			app.Settings.Base.Merge.Reviewers = []string{c.login}
			h.mu.Lock()
			h.reviews, h.perm, h.badPerm = review(state, c.login), c.perm, c.badPerm
			h.mu.Unlock()
			f, err := app.prFacts(context.Background(), "acme/app", 42)
			lookups := failedOnce(h, c.badPerm)
			if err != nil {
				t.Fatalf("%s, %s: %v", c.name, state, err)
			}
			if lookups != c.lookups {
				t.Errorf("%s, %s: permission lookups %q, want %q", c.name, state, lookups, c.lookups)
			}
			if state == "APPROVED" {
				if f.Approvals != 0 || strings.Join(f.Reviewers, ",") != c.reviewers {
					t.Errorf("%s: Approvals = %d, Reviewers = %v, want 0 and %q", c.name, f.Approvals, f.Reviewers, c.reviewers)
				}
			} else if f.ChangesAsked != c.asked {
				t.Errorf("%s: ChangesAsked = %v, want %v", c.name, f.ChangesAsked, c.asked)
			}
		}
	}
}

// TestFactsTrustedAccountPastCap: once approvals from people use up the
// permission lookups (maxReviewerChecks), a trusted account that isn't a bot
// can't be checked, so it neither approves nor asks for changes (#1652).
func TestFactsTrustedAccountPastCap(t *testing.T) {
	t.Parallel()
	review := func(state, login string) string {
		return `{"state":"` + state + `","commit_id":"abc123","user":{"login":"` + login + `"},"submitted_at":"2026-11-01T10:00:00Z"}`
	}
	var people, want []string
	for i := range maxReviewerChecks { // approvals from accounts without write access use up the cap
		people = append(people, review("APPROVED", "a"+itoa(i)))
		want = append(want, "a"+itoa(i))
	}
	for _, state := range []string{"APPROVED", "CHANGES_REQUESTED"} {
		_, app, h := mergeSite(t)
		app.Settings.Base.Merge.Reviewers = []string{"lead"}
		h.mu.Lock()
		h.reviews, h.perm = "["+strings.Join(append(append([]string{}, people...), review(state, "lead")), ",")+"]", "write"
		h.mu.Unlock()
		f, err := app.prFacts(context.Background(), "acme/app", 42)
		if err != nil {
			t.Fatalf("%s: %v", state, err)
		}
		h.mu.Lock()
		lookups := strings.Join(h.lookups, ",")
		h.mu.Unlock()
		if lookups != strings.Join(want, ",") {
			t.Errorf("%s: permission lookups %q, want %q", state, lookups, strings.Join(want, ","))
		}
		if f.Approvals != 0 || len(f.Reviewers) != 0 || f.ChangesAsked {
			t.Errorf("%s: Approvals = %d, Reviewers = %v, ChangesAsked = %v; want 0, none, false",
				state, f.Approvals, f.Reviewers, f.ChangesAsked)
		}
	}
}

// #2046: lookups by group. 12 contributors' approvals don't crowd out a
// collaborator's (the listed group goes first); within a group, "Review on
// <SHA>: Approve" comments are looked up newest first; a writer's "Request
// changes" comment behind 12 newer outsiders' verdicts still asks; and an
// outsider's request newer than a writer's approval is looked up last and
// asks (a writer can show as NONE, #524), while outsiders' approvals use
// no lookups.
func TestFactsLookupOrderByGroup(t *testing.T) {
	t.Parallel()
	review := func(login, assoc string) string {
		return `{"state":"APPROVED","commit_id":"abc123","user":{"login":"` + login + `"},"author_association":"` + assoc + `","submitted_at":"2026-11-01T10:00:00Z"}`
	}
	verdict := func(login, assoc, at, says string) string {
		return `{"body":"Review on abc123: ` + says + `","user":{"login":"` + login + `"},"author_association":"` + assoc + `","created_at":"` + at + `","updated_at":"` + at + `"}`
	}
	var contributors, contribLookups, outsiders []string
	for i := range 12 {
		login := fmt.Sprintf("c%02d", i)
		contributors = append(contributors, review(login, "CONTRIBUTOR"))
		if i < maxReviewerChecks-1 {
			contribLookups = append(contribLookups, login)
		}
		says := "Approve"
		if i%2 == 0 {
			says = "Request changes"
		}
		outsiders = append(outsiders, verdict(fmt.Sprintf("o%02d", i), "NONE", fmt.Sprintf("2026-11-01T12:%02d:00Z", i), says))
	}
	for _, c := range []struct {
		name, reviews, comments string
		approvals               int
		reviewers, lookups      string
		asked                   bool
	}{
		{name: "12 contributors and a collaborator", reviews: "[" + strings.Join(append(contributors, review("rev", "COLLABORATOR")), ",") + "]", comments: `[]`,
			approvals: 1, reviewers: "rev", lookups: "rev," + strings.Join(contribLookups, ",")},
		{name: "newest comment first", reviews: `[]`,
			comments:  "[" + verdict("lead", "COLLABORATOR", "2026-11-01T10:00:00Z", "Approve") + "," + verdict("rev", "COLLABORATOR", "2026-11-01T11:00:00Z", "Approve") + "]",
			reviewers: "rev", lookups: "rev"},
		{name: "newest comment first, the other way", reviews: `[]`,
			comments:  "[" + verdict("rev", "COLLABORATOR", "2026-11-01T10:00:00Z", "Approve") + "," + verdict("lead", "COLLABORATOR", "2026-11-01T11:00:00Z", "Approve") + "]",
			reviewers: "lead", lookups: "lead"},
		{name: "writer asks behind 12 outsiders", reviews: `[]`,
			comments: "[" + strings.Join(append([]string{verdict("lead", "COLLABORATOR", "2026-11-01T10:00:00Z", "Request changes")}, outsiders...), ",") + "]",
			asked:    true},
		{name: "outsider asks after a writer approves", reviews: `[]`,
			comments:  "[" + verdict("rev", "COLLABORATOR", "2026-11-01T10:00:00Z", "Approve") + "," + verdict("lead", "NONE", "2026-11-01T11:00:00Z", "Request changes") + "]",
			reviewers: "rev", lookups: "rev,lead", asked: true},
	} {
		_, app, h := mergeSite(t)
		h.mu.Lock()
		h.reviews, h.comments, h.perm = c.reviews, c.comments, "write"
		h.mu.Unlock()
		f, err := app.prFacts(context.Background(), "acme/app", 42)
		h.mu.Lock()
		lookups := h.lookups
		h.mu.Unlock()
		if err != nil || f.Approvals != c.approvals || strings.Join(f.Reviewers, ",") != c.reviewers {
			t.Errorf("%s: Approvals = %d, Reviewers = %v (%v), want %d and %q", c.name, f.Approvals, f.Reviewers, err, c.approvals, c.reviewers)
		}
		if f.ChangesAsked != c.asked {
			t.Errorf("%s: ChangesAsked = %v, want %v", c.name, f.ChangesAsked, c.asked)
		}
		if c.lookups != "" && strings.Join(lookups, ",") != c.lookups {
			t.Errorf("%s: permission lookups %q, want %q", c.name, strings.Join(lookups, ","), c.lookups)
		}
		if c.lookups == "" && (len(lookups) == 0 || lookups[0] != "lead") {
			t.Errorf("%s: permission lookups %q, want lead's first", c.name, strings.Join(lookups, ","))
		}
	}
}
