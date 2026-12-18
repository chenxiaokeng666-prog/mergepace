package store

import (
	"context"
	"time"
)

// SavePrincipleReviewAnswers saves the reviewer-checked principles'
// answers on head, pull request pr's head commit in repo, as the merge
// check read them from the counting reviews (#5528): one result each (pass,
// fail, not_touched or waiting_for_review), with why (who failed it and
// their reason, shown as outside text), under version (the reviewer-checked
// principles in force). Every server copy, and the same one after a
// restart, then offers Let it merge for a principle a review failed and
// sends a builder back for one, without reading the reviews again
// (PrincipleReviewAnswers). It keeps them as SavePrincipleResults keeps
// the rule checks' results: a save for the same head replaces the earlier
// one, the pull request's other heads saved before at are dropped, and
// past the per-repository cap the oldest heads go.
func (db *DB) SavePrincipleReviewAnswers(ctx context.Context, repo string, pr int, head, version string, answers []PrincipleResult, at time.Time) error {
	return db.saveHeadResults(ctx, "principle_review_answers", repo, pr, head, version, answers, at)
}

// PrincipleReviewAnswers returns the reviewer answers saved for head, pull
// request pr's head commit in repo, and the version of the principles they
// were read under; ok is false when none are saved.
func (db *DB) PrincipleReviewAnswers(ctx context.Context, repo string, pr int, head string) (version string, answers []PrincipleResult, ok bool, err error) {
	return db.headResults(ctx, "principle_review_answers", repo, pr, head)
}
